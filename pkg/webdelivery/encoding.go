package webdelivery

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/profiler"
)

// Encoding negotiates gzip and identity, preferring gzip on a tie.
func Encoding(header http.Header) string {
	gzipQuality, identityQuality, wildcardQuality := -1.0, -1.0, -1.0
	for _, field := range header.Values("Accept-Encoding") {
		for _, entry := range strings.Split(field, ",") {
			coding, parameters, _ := strings.Cut(entry, ";")
			quality := 1.0
			for _, parameter := range strings.Split(parameters, ";") {
				key, raw, _ := strings.Cut(strings.TrimSpace(parameter), "=")
				if !strings.EqualFold(key, "q") {
					continue
				}
				parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
				quality = 0
				if err == nil && parsed >= 0 && parsed <= 1 {
					quality = parsed
				}
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip":
				gzipQuality = quality
			case "identity":
				identityQuality = quality
			case "*":
				wildcardQuality = quality
			}
		}
	}
	if gzipQuality < 0 {
		gzipQuality = wildcardQuality
	}
	if identityQuality < 0 && wildcardQuality != 0 {
		identityQuality = 1
	}
	if gzipQuality > 0 && gzipQuality >= identityQuality {
		return "gzip"
	}
	if identityQuality > 0 {
		return "identity"
	}
	return ""
}

// WriteText sends a complete public representation with a known identity length.
func WriteText(writer http.ResponseWriter, request *http.Request, contentType string, payload []byte) error {
	writer.Header().Add("Vary", "Accept-Encoding")
	encoding := Encoding(request.Header)
	if encoding == "" {
		http.Error(writer, "No acceptable content encoding", http.StatusNotAcceptable)
		return nil
	}
	writer.Header().Set("Content-Type", contentType)
	if encoding == "identity" {
		writer.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if request.Method == http.MethodHead {
			return nil
		}
		_, err := writer.Write(payload)
		return err
	}
	writer.Header().Set("Content-Encoding", "gzip")
	if request.Method == http.MethodHead {
		return nil
	}
	compressed, err := gzip.NewWriterLevel(writer, gzip.BestSpeed)
	if err != nil {
		return err
	}
	if _, err := compressed.Write(payload); err != nil {
		return err
	}
	return compressed.Close()
}

// EventStream belongs to the handler goroutine. A write deadline limits a
// stalled transport, while SQL and idle time between events use their own lifecycle.
type EventStream struct {
	diagnostics    context.Context
	rawBytes       uint64
	serializeStart time.Time
	serializeTime  time.Duration
	writer         http.ResponseWriter
	controller     *http.ResponseController
	compressed     *gzip.Writer
	markerDigest   hash.Hash
	markerCount    int
	resumeCount    int
	resumeDigest   string
	timer          *time.Timer
	pendingMarkers int
	pendingBytes   int
	firstSent      bool
	batchMarkers   bool
	markerBatch    []byte
}

func OpenEventStream(writer http.ResponseWriter, request *http.Request) (*EventStream, error) {
	writer.Header().Add("Vary", "Accept-Encoding")
	encoding := Encoding(request.Header)
	if encoding == "" {
		http.Error(writer, "No acceptable content encoding", http.StatusNotAcceptable)
		return nil, nil
	}
	writer.Header().Set("Content-Type", "text/event-stream")
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("X-Accel-Buffering", "no")
	stream := &EventStream{
		writer: writer, controller: http.NewResponseController(writer),
		batchMarkers: request.URL.Query().Get("batch") == "1",
	}
	if stream.batchMarkers && request.URL.Query().Get("cursor") == "1" {
		stream.markerDigest = sha256.New()
		count, digest, supplied := strings.Cut(request.URL.Query().Get("resume"), ".")
		if parsed, err := strconv.Atoi(count); supplied && err == nil && parsed > 0 && parsed <= 100000 && len(digest) == 64 {
			stream.resumeCount, stream.resumeDigest = parsed, digest
		}
	}
	if profiler.Enabled(request.Context()) {
		stream.diagnostics = request.Context()
	}
	if encoding == "gzip" {
		writer.Header().Set("Content-Encoding", "gzip")
		stream.compressed, _ = gzip.NewWriterLevel(writer, gzip.BestSpeed)
	}
	if request.Method == http.MethodHead {
		return nil, nil
	}
	stream.beginWrite()
	defer stream.endWrite()
	if err := stream.controller.Flush(); err != nil {
		if errors.Is(err, http.ErrNotSupported) {
			writer.Header().Del("Content-Encoding")
			http.Error(writer, "Streaming unsupported", http.StatusInternalServerError)
		}
		return nil, err
	}
	return stream, nil
}

func (stream *EventStream) beginWrite() {
	_ = stream.controller.SetWriteDeadline(time.Now().Add(45 * time.Second))
}

func (stream *EventStream) endWrite() {
	_ = stream.controller.SetWriteDeadline(time.Time{})
}

func (stream *EventStream) Send(event, payload string) error {
	if event == "done" && payload == "end" && stream.markerCount < stream.resumeCount {
		payload = "reset"
		profiler.Count(stream.diagnostics, "sse/resume-reset", 1)
	}
	stream.beginWrite()
	defer stream.endWrite()
	if err := stream.writeMarkerBatch(); err != nil {
		return err
	}
	return stream.writeEvent(event, payload)
}

func (stream *EventStream) writeMarkerBatch() error {
	if len(stream.markerBatch) == 0 {
		return nil
	}
	stream.markerBatch = append(stream.markerBatch, ']')
	err := stream.writeMarkerEvent("markers", stream.markerBatch)
	stream.markerBatch = stream.markerBatch[:0]
	return err
}

func (stream *EventStream) writeEvent(event, payload string) error {
	var destination io.Writer = stream.writer
	if stream.compressed != nil {
		destination = stream.compressed
	}
	if event != "" {
		written, err := fmt.Fprintf(destination, "event: %s\n", event)
		stream.countBytes(written)
		if err != nil {
			return err
		}
	}
	return stream.writePayload(destination, []byte(payload))
}

func (stream *EventStream) writeMarkerEvent(event string, payload []byte) error {
	var destination io.Writer = stream.writer
	if stream.compressed != nil {
		destination = stream.compressed
	}
	if stream.markerDigest != nil {
		var digest [sha256.Size]byte
		written, err := fmt.Fprintf(destination, "id: %d.%x\n", stream.markerCount, stream.markerDigest.Sum(digest[:0]))
		stream.countBytes(written)
		if err != nil {
			return err
		}
	}
	if event != "" {
		written, err := fmt.Fprintf(destination, "event: %s\n", event)
		stream.countBytes(written)
		if err != nil {
			return err
		}
	}
	return stream.writePayload(destination, payload)
}

func (stream *EventStream) writePayload(destination io.Writer, payload []byte) error {
	if _, err := io.WriteString(destination, "data: "); err != nil {
		return err
	}
	if _, err := destination.Write(payload); err != nil {
		return err
	}
	if _, err := io.WriteString(destination, "\n\n"); err != nil {
		return err
	}
	stream.countBytes(len(payload) + len("data: \n\n"))
	return nil
}

func (stream *EventStream) countBytes(written int) {
	if stream.diagnostics != nil && written > 0 {
		stream.rawBytes += uint64(written)
	}
}

func (stream *EventStream) Flush() error {
	if stream.diagnostics != nil {
		started := time.Now()
		defer func() {
			profiler.Stage(stream.diagnostics, "sse/flush", started, time.Since(started))
			profiler.Count(stream.diagnostics, "sse/raw-bytes", stream.rawBytes)
			stream.rawBytes = 0
			stream.reportSerialization()
		}()
	}
	stream.Stop()
	stream.pendingMarkers = 0
	stream.pendingBytes = 0
	stream.beginWrite()
	defer stream.endWrite()
	if err := stream.writeMarkerBatch(); err != nil {
		return err
	}
	if stream.compressed != nil {
		if stream.diagnostics != nil {
			started := time.Now()
			err := stream.compressed.Flush()
			profiler.Stage(stream.diagnostics, "sse/gzip-flush", started, time.Since(started))
			if err != nil {
				return err
			}
		} else if err := stream.compressed.Flush(); err != nil {
			return err
		}
	}
	if stream.diagnostics != nil {
		started := time.Now()
		defer func() { profiler.Stage(stream.diagnostics, "sse/transport-flush", started, time.Since(started)) }()
	}
	return stream.controller.Flush()
}

func (stream *EventStream) Finish() error {
	if stream.diagnostics != nil {
		defer func() { profiler.Count(stream.diagnostics, "sse/raw-bytes", stream.rawBytes); stream.rawBytes = 0 }()
		defer stream.reportSerialization()
	}
	stream.beginWrite()
	defer stream.endWrite()
	if err := stream.writeMarkerBatch(); err != nil {
		return err
	}
	if stream.compressed != nil {
		if err := stream.compressed.Close(); err != nil {
			return err
		}
	}
	return stream.controller.Flush()
}

func (stream *EventStream) SendJSONMarker(marker any) error {
	var started time.Time
	if stream.diagnostics != nil {
		started = time.Now()
		if stream.serializeStart.IsZero() {
			stream.serializeStart = started
		}
	}
	payload, err := json.Marshal(marker)
	if !started.IsZero() {
		stream.serializeTime += time.Since(started)
	}
	if err != nil {
		return err
	}
	return stream.SendMarker(payload)
}

func (stream *EventStream) reportSerialization() {
	if !stream.serializeStart.IsZero() {
		profiler.Stage(stream.diagnostics, "sse/serialize", stream.serializeStart, stream.serializeTime)
		stream.serializeStart = time.Time{}
		stream.serializeTime = 0
	}
}

// SendMarker flushes the first marker immediately and caps each later batch
// independently of how quickly SQL produces the next page.
func (stream *EventStream) SendMarker(payload []byte) error {
	if stream.markerDigest != nil {
		_, _ = stream.markerDigest.Write(payload)
		_, _ = stream.markerDigest.Write([]byte{'\n'})
		stream.markerCount++
		if stream.markerCount <= stream.resumeCount {
			if stream.markerCount == stream.resumeCount {
				var digest [sha256.Size]byte
				if hex.EncodeToString(stream.markerDigest.Sum(digest[:0])) != stream.resumeDigest {
					profiler.Count(stream.diagnostics, "sse/resume-reset", 1)
					if err := stream.Send("done", "reset"); err != nil {
						return err
					}
					_ = stream.Finish()
					return errors.New("marker stream prefix changed")
				}
				profiler.Count(stream.diagnostics, "sse/resumed-markers", uint64(stream.resumeCount)) // #nosec G115 -- the parsed resume count is bounded to 1–100000.
			}
			return nil
		}
	}
	if stream.batchMarkers && stream.firstSent {
		separator := byte(',')
		if len(stream.markerBatch) == 0 {
			separator = '['
		}
		stream.markerBatch = append(stream.markerBatch, separator)
		stream.markerBatch = append(stream.markerBatch, payload...)
	} else {
		stream.beginWrite()
		err := stream.writeMarkerEvent("", payload)
		stream.endWrite()
		if err != nil {
			return err
		}
	}
	stream.pendingMarkers++
	stream.pendingBytes += len(payload) + len("data: \n\n")
	maxMarkers, maxBytes, delay := 32, 16<<10, 16*time.Millisecond
	if stream.batchMarkers {
		maxMarkers, maxBytes, delay = 64, 32<<10, 24*time.Millisecond
	}
	if !stream.firstSent || stream.pendingMarkers >= maxMarkers || stream.pendingBytes >= maxBytes {
		stream.firstSent = true
		return stream.Flush()
	}
	if stream.pendingMarkers == 1 {
		if stream.timer == nil {
			stream.timer = time.NewTimer(delay)
		} else {
			stream.timer.Reset(delay)
		}
	}
	return nil
}

func (stream *EventStream) FlushDue() <-chan time.Time {
	if stream.timer != nil && stream.pendingMarkers > 0 {
		return stream.timer.C
	}
	return nil
}

func (stream *EventStream) Stop() {
	if stream.timer != nil {
		stream.timer.Stop()
	}
}

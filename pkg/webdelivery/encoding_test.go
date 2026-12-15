package webdelivery

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEncodingNegotiation(t *testing.T) {
	for _, example := range []struct{ header, want string }{
		{"", "identity"}, {"br, GZIP", "gzip"}, {"gzip;q=0,*;q=1", "identity"},
		{"gzip;q=0, identity;q=0", ""}, {"*;q=0, gzip", "gzip"},
		{"gzip;q=0.1, identity;q=0.9", "identity"}, {"gzip;q=NaN", "identity"},
	} {
		if got := Encoding(http.Header{"Accept-Encoding": {example.header}}); got != example.want {
			t.Errorf("Encoding(%q) = %q, want %q", example.header, got, example.want)
		}
	}
}

func TestEventStreamFlushesFirstMarkerAndCancels(t *testing.T) {
	for _, protocol := range []string{"http/1.1", "h2"} {
		for _, encoding := range []string{"identity", "gzip"} {
			t.Run(protocol+"/"+encoding, func(t *testing.T) {
				firstReady, nextReady := make(chan struct{}), make(chan struct{})
				stopped := make(chan struct{})
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					defer close(stopped)
					stream, err := OpenEventStream(writer, request)
					if err != nil || stream == nil {
						return
					}
					defer stream.Stop()
					select {
					case <-firstReady:
					case <-request.Context().Done():
						return
					}
					if stream.SendMarker([]byte(`{"lat":12.345678901234,"doseRate":0.125}`)) != nil {
						return
					}
					select {
					case <-nextReady:
						_ = stream.Send("done", "end")
						_ = stream.Finish()
					case <-request.Context().Done():
					}
				}))
				server.EnableHTTP2 = protocol == "h2"
				server.StartTLS()
				defer server.Close()
				client := server.Client()
				client.Timeout = 5 * time.Second
				request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
				request.Header.Set("Accept-Encoding", encoding)
				response, err := client.Do(request)
				if err != nil {
					t.Fatalf("waiting for headers before SQL result: %v", err)
				}
				defer response.Body.Close()
				if got := response.TLS.NegotiatedProtocol; got != protocol && !(got == "" && protocol == "http/1.1") {
					t.Fatalf("ALPN = %q, want %s", got, protocol)
				}
				close(firstReady)
				var decoded io.Reader = response.Body
				if encoding == "gzip" {
					compressed, err := gzip.NewReader(response.Body)
					if err != nil {
						t.Fatal(err)
					}
					defer compressed.Close()
					decoded = compressed
				}
				line, err := bufio.NewReader(decoded).ReadString('\n')
				if err != nil || !strings.Contains(line, `12.345678901234`) {
					t.Fatalf("first marker before next result = %q, %v", line, err)
				}
				response.Body.Close()
				select {
				case <-stopped:
				case <-time.After(2 * time.Second):
					t.Fatal("disconnect did not release the stream")
				}
			})
		}
	}
}

func TestEventStreamPreservesEventsAndFinishesGzip(t *testing.T) {
	getBody := func(encoding string) []byte {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Accept-Encoding", encoding)
		writer := httptest.NewRecorder()
		stream, err := OpenEventStream(writer, request)
		if err != nil || stream == nil {
			t.Fatalf("open stream: %v", err)
		}
		defer stream.Stop()
		for _, event := range [][2]string{{"bounds", `{}`}, {"", `{"id":1,"height":815.25}`}, {"", `{"id":2}`}, {"meta", `{}`}, {"done", "end"}} {
			if event[0] == "" {
				err = stream.SendMarker([]byte(event[1]))
			} else {
				err = stream.Send(event[0], event[1])
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := stream.Finish(); err != nil {
			t.Fatal(err)
		}
		if encoding == "identity" {
			return writer.Body.Bytes()
		}
		decoded, err := gzip.NewReader(writer.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer decoded.Close()
		body, err := io.ReadAll(decoded)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	plain, compressed := getBody("identity"), getBody("gzip")
	if string(plain) != string(compressed) {
		t.Fatalf("SSE content changed: %q vs %q", plain, compressed)
	}
}

func TestEventStreamBatchesAfterFirstMarker(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/?batch=1", nil)
	writer := httptest.NewRecorder()
	stream, err := OpenEventStream(writer, request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Stop()
	if err := stream.SendMarker([]byte("{\"id\":1}")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(writer.Body.String(), "data: {\"id\":1}\n\n") {
		t.Fatal("first marker was not sent immediately")
	}
	for _, marker := range []string{"{\"id\":2}", "{\"id\":3}"} {
		if err := stream.SendMarker([]byte(marker)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Send("done", "end"); err != nil {
		t.Fatal(err)
	}
	if err := stream.Finish(); err != nil {
		t.Fatal(err)
	}
	want := "data: {\"id\":1}\n\nevent: markers\ndata: [{\"id\":2},{\"id\":3}]\n\nevent: done\ndata: end\n\n"
	if got := writer.Body.String(); got != want {
		t.Fatalf("stream = %q, want %q", got, want)
	}
}

func TestEventStreamResumesAnUnchangedPrefix(t *testing.T) {
	markers := []string{`{"id":9007199254740993,"lat":12.345678901234}`, `{"id":2}`, `{"id":3}`}
	streamResponse := func(cursor string, markers []string) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/?batch=1&cursor=1&resume="+cursor, nil)
		request.Header.Set("Accept-Encoding", "gzip")
		writer := httptest.NewRecorder()
		stream, err := OpenEventStream(writer, request)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Stop()
		interrupted := false
		for _, marker := range markers {
			if err := stream.SendMarker([]byte(marker)); err != nil {
				interrupted = true
				break
			}
		}
		if !interrupted {
			if err := stream.Send("done", "end"); err != nil {
				t.Fatal(err)
			}
			if err := stream.Finish(); err != nil {
				t.Fatal(err)
			}
		}
		compressed, err := gzip.NewReader(writer.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer compressed.Close()
		body, err := io.ReadAll(compressed)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	first := streamResponse("", markers)
	cursor, _, _ := strings.Cut(strings.TrimPrefix(first, "id: "), "\n")
	if !strings.HasPrefix(cursor, "1.") || !strings.Contains(first, markers[0]) {
		t.Fatalf("first marker or cursor missing: %s", first)
	}
	if resumed := streamResponse(cursor, markers); strings.Contains(resumed, markers[0]) ||
		!strings.Contains(resumed, markers[1]) || !strings.Contains(resumed, markers[2]) || !strings.Contains(resumed, "data: end") {
		t.Fatalf("resume did not transfer exactly the suffix: %s", resumed)
	}
	for _, updated := range [][]string{{}, {`{"id":9007199254740993,"lat":12.345678901235}`, markers[1]}} {
		if reset := streamResponse(cursor, updated); !strings.Contains(reset, "data: reset") || strings.Contains(reset, markers[1]) {
			t.Fatalf("changed or deleted prefix did not invalidate the cursor: %s", reset)
		}
	}
}

func TestPreparedFramesShareResponseGzipMember(t *testing.T) {
	const prefix = "event: region\ndata: {\"regionID\":0,\"payload\":"
	const marker = `{"id":42,"lat":12.345678901234}`
	for _, legacy := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Accept-Encoding", "gzip")
		writer := httptest.NewRecorder()
		stream, err := OpenEventStream(writer, request)
		if err != nil {
			t.Fatal(err)
		}
		if err = stream.Send("revision", "1"); err != nil {
			t.Fatal(err)
		}
		if err = stream.Flush(); err != nil {
			t.Fatal(err)
		}
		block := PreparedMarkerBlock{Kind: PreparedMarker, RawBytes: len(marker), Payload: []byte(marker), Plain: !legacy}
		if legacy {
			var compressed bytes.Buffer
			encoder := gzip.NewWriter(&compressed)
			if _, err := io.WriteString(encoder, marker); err != nil {
				t.Fatal(err)
			}
			if err := encoder.Close(); err != nil {
				t.Fatal(err)
			}
			block.Payload = compressed.Bytes()
			for _, invalid := range [][]byte{
				block.Payload[:len(block.Payload)-1],
				bytes.Replace(block.Payload, block.Payload[len(block.Payload)-8:], make([]byte, 8), 1),
			} {
				corrupt := block
				corrupt.Payload = invalid
				if err := stream.SendPreparedMarkers([]byte(prefix), corrupt); err == nil {
					t.Fatal("damaged legacy gzip was accepted")
				}
			}
		}
		if err := stream.SendPreparedMarkers([]byte(prefix), block); err != nil {
			t.Fatal(err)
		}
		if err := stream.Send("done", "end"); err != nil {
			t.Fatal(err)
		}
		if err := stream.Finish(); err != nil {
			t.Fatal(err)
		}
		body := bytes.NewReader(writer.Body.Bytes())
		decoder, err := gzip.NewReader(body)
		if err != nil {
			t.Fatal(err)
		}
		decoder.Multistream(false)
		decoded, err := io.ReadAll(decoder)
		decoder.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := "event: revision\ndata: 1\n\n" + prefix + marker + "}\n\nevent: done\ndata: end\n\n"
		if string(decoded) != want || body.Len() != 0 {
			t.Fatalf("gzip body = %q with %d trailing bytes", decoded, body.Len())
		}
	}
}

func TestInterruptedGzipStreamLeavesNoValidTrailerAndPoolCanReuseWriter(t *testing.T) {
	pool := NewCompressorPool(1)
	for _, cancelled := range []bool{true, false} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Accept-Encoding", "gzip")
		writer := httptest.NewRecorder()
		stream, err := OpenEventStream(writer, request, pool)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send("done", "end"); err != nil {
			t.Fatal(err)
		}
		if err := stream.Flush(); err != nil {
			t.Fatal(err)
		}
		if cancelled {
			stream.Stop()
		} else if err := stream.Finish(); err != nil {
			t.Fatal(err)
		}
		decoder, err := gzip.NewReader(writer.Body)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(decoder)
		decoder.Close()
		if string(payload) != "event: done\ndata: end\n\n" {
			t.Fatalf("unexpected payload: %q", payload)
		}
		if cancelled && !errors.Is(err, io.ErrUnexpectedEOF) || !cancelled && err != nil {
			t.Fatalf("cancelled=%t, read error=%v", cancelled, err)
		}
	}
}

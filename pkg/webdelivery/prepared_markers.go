package webdelivery

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const preparedMarkerLimit = 32 << 20
const preparedMarkerBudget = 512 << 20
const preparedMarkerMemoryBudget = 16 << 20
const preparedMarkerMemoryFileLimit = 512 << 10
const preparedMarkerHeader = 25 + sha256.Size

type PreparedMarkerBlock struct {
	Kind     byte
	Date, ID int64
	RawBytes int
	Payload  []byte
}

const (
	PreparedMarker byte = iota + 1
	PreparedMarkers
	PreparedSummary
)

type preparedMarkerRequest struct {
	key   string
	fence chan (<-chan struct{})
}

type preparedMarkerMemoryRequest struct {
	key   string
	reply chan string
}

type preparedMarkerMemoryEntry struct {
	key, packageBytes string
}

type preparedMarkerPublication struct {
	key, temporary string
	result         chan error
}

// PreparedMarkerCache gives each key one producer. File access belongs to
// request workers, except publication and eviction, which share one disk lane.
type PreparedMarkerCache struct {
	directory   string
	stop        <-chan struct{}
	request     chan preparedMarkerRequest
	release     chan string
	publishJobs chan preparedMarkerPublication
	lookup      chan preparedMarkerMemoryRequest
	remember    chan preparedMarkerMemoryEntry
}

func NewPreparedMarkerCache(directory string, stop <-chan struct{}) (*PreparedMarkerCache, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	cache := &PreparedMarkerCache{
		directory:   directory,
		stop:        stop,
		request:     make(chan preparedMarkerRequest),
		release:     make(chan string),
		publishJobs: make(chan preparedMarkerPublication),
		lookup:      make(chan preparedMarkerMemoryRequest),
		remember:    make(chan preparedMarkerMemoryEntry),
	}
	go cache.run()
	return cache, nil
}

func (cache *PreparedMarkerCache) run() {
	pending := make(map[string]chan struct{})
	memory := make(map[string]string)
	var memoryOrder []string
	var memoryBytes int
	go func() {
		for {
			select {
			case <-cache.stop:
				return
			case job := <-cache.publishJobs:
				job.result <- cache.publish(job.key, job.temporary)
			}
		}
	}()
	for {
		select {
		case <-cache.stop:
			for _, fence := range pending {
				close(fence)
			}
			return
		case request := <-cache.lookup:
			request.reply <- memory[request.key]
		case entry := <-cache.remember:
			previous := memory[entry.key]
			if entry.packageBytes == "" {
				if previous != "" {
					for index, key := range memoryOrder {
						if key == entry.key {
							memoryOrder = append(memoryOrder[:index], memoryOrder[index+1:]...)
							break
						}
					}
					memoryBytes -= len(previous)
					delete(memory, entry.key)
				}
				continue
			}
			if previous == "" {
				memoryOrder = append(memoryOrder, entry.key)
			}
			memoryBytes += len(entry.packageBytes) - len(previous)
			memory[entry.key] = entry.packageBytes
			for memoryBytes > preparedMarkerMemoryBudget {
				key := memoryOrder[0]
				memoryOrder = memoryOrder[1:]
				memoryBytes -= len(memory[key])
				delete(memory, key)
			}
		case request := <-cache.request:
			if existing := pending[request.key]; existing != nil {
				request.fence <- existing
			} else if len(pending) >= 4 {
				// A full cache lane leaves other requests on the live path.
				close(request.fence)
			} else {
				pending[request.key] = make(chan struct{})
				request.fence <- nil
			}
		case key := <-cache.release:
			close(pending[key])
			delete(pending, key)
		}
	}
}

// Claim returns a wait channel for a concurrent producer, or the release
// function for this producer. A nil pair means the cache lane is full.
func (cache *PreparedMarkerCache) Claim(key string, stop <-chan struct{}) (<-chan struct{}, func()) {
	reply := make(chan (<-chan struct{}), 1)
	select {
	case cache.request <- preparedMarkerRequest{key: key, fence: reply}:
	case <-stop:
		return nil, nil
	case <-cache.stop:
		return nil, nil
	}
	wait, admitted := <-reply
	if !admitted || wait != nil {
		return wait, nil
	}
	return nil, func() {
		select {
		case cache.release <- key:
		case <-cache.stop:
		}
	}
}

type PreparedMarkerReader struct {
	io.Reader
	file   *os.File
	memory bool
}

func (reader *PreparedMarkerReader) InMemory() bool { return reader.memory }

func (reader *PreparedMarkerReader) Close() {
	if reader.file != nil {
		reader.file.Close()
	}
}

func (cache *PreparedMarkerCache) Open(key string) (*PreparedMarkerReader, error) {
	reply := make(chan string, 1)
	select {
	case cache.lookup <- preparedMarkerMemoryRequest{key: key, reply: reply}:
	case <-cache.stop:
		return nil, errors.New("prepared marker cache stopped")
	}
	if stored := <-reply; stored != "" {
		return &PreparedMarkerReader{Reader: strings.NewReader(stored), memory: true}, nil
	}
	file, err := os.Open(filepath.Join(cache.directory, key+".block"))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > preparedMarkerLimit {
		file.Close()
		return nil, errors.New("invalid prepared marker file")
	}
	if info.Size() <= preparedMarkerMemoryFileLimit {
		contents, err := io.ReadAll(io.LimitReader(file, preparedMarkerMemoryFileLimit+1))
		if err != nil || int64(len(contents)) != info.Size() {
			file.Close()
			return nil, errors.New("cannot load prepared marker file")
		}
		return &PreparedMarkerReader{Reader: bytes.NewReader(contents), file: file}, nil
	}
	return &PreparedMarkerReader{Reader: file, file: file}, nil
}

// Remember retains only fully verified packages. Rewind the memory-sized
// reader after validation instead of reopening the published path.
func (cache *PreparedMarkerCache) Remember(key string, reader *PreparedMarkerReader) {
	if contents, ok := reader.Reader.(*bytes.Reader); ok {
		_, _ = contents.Seek(0, io.SeekStart)
		if encoded, err := io.ReadAll(contents); err == nil {
			cache.rememberEntry(preparedMarkerMemoryEntry{key: key, packageBytes: string(encoded)})
		}
	}
}

func (cache *PreparedMarkerCache) rememberEntry(entry preparedMarkerMemoryEntry) {
	select {
	case cache.remember <- entry:
	case <-cache.stop:
	}
}

func (cache *PreparedMarkerCache) Remove(key string, reader *PreparedMarkerReader) {
	if reader.file == nil {
		cache.rememberEntry(preparedMarkerMemoryEntry{key: key})
		return
	}
	opened, err := reader.file.Stat()
	if err != nil {
		return
	}
	path := filepath.Join(cache.directory, key+".block")
	current, err := os.Stat(path)
	if err == nil && os.SameFile(opened, current) {
		_ = os.Remove(path)
	}
}

type PreparedMarkerWriter struct {
	file  *os.File
	bytes int64
	gzip  *gzip.Writer
	block bytes.Buffer
}

func (cache *PreparedMarkerCache) Create() (*PreparedMarkerWriter, error) {
	file, err := os.CreateTemp(cache.directory, ".package-*")
	if err != nil {
		return nil, err
	}
	return &PreparedMarkerWriter{file: file}, nil
}

func (writer *PreparedMarkerWriter) Discard() {
	writer.file.Close()
	_ = os.Remove(writer.file.Name())
}

func (writer *PreparedMarkerWriter) Add(kind byte, date, id int64, source string) error {
	if len(source) > 4<<20 {
		return errors.New("prepared marker frame exceeds limit")
	}
	writer.block.Reset()
	if kind == PreparedMarker || kind == PreparedMarkers {
		if writer.gzip == nil {
			writer.gzip, _ = gzip.NewWriterLevel(&writer.block, gzip.BestSpeed)
		} else {
			writer.gzip.Reset(&writer.block)
		}
		if _, err := io.WriteString(writer.gzip, source); err != nil {
			return err
		}
		if err := writer.gzip.Close(); err != nil {
			return err
		}
	} else {
		writer.block.WriteString(source)
	}
	size := int64(preparedMarkerHeader + writer.block.Len())
	if writer.bytes+size > preparedMarkerLimit {
		return errors.New("prepared marker package exceeds limit")
	}
	var header [preparedMarkerHeader]byte
	header[0] = kind
	binary.BigEndian.PutUint64(header[1:9], uint64(date))
	binary.BigEndian.PutUint64(header[9:17], uint64(id))
	binary.BigEndian.PutUint32(header[17:21], uint32(len(source)))
	binary.BigEndian.PutUint32(header[21:25], uint32(writer.block.Len()))
	digest := preparedMarkerDigest(header[:25], writer.block.Bytes())
	copy(header[25:], digest[:])
	if _, err := writer.file.Write(header[:]); err != nil {
		return err
	}
	if _, err := writer.file.Write(writer.block.Bytes()); err != nil {
		return err
	}
	writer.bytes += size
	return nil
}

func preparedMarkerDigest(header, payload []byte) [sha256.Size]byte {
	digest := sha256.New()
	digest.Write(header)
	digest.Write(payload)
	var result [sha256.Size]byte
	digest.Sum(result[:0])
	return result
}

// Commit sends ownership of a closed staging file to the disk lane.
func (cache *PreparedMarkerCache) Commit(key string, writer *PreparedMarkerWriter) (int64, error) {
	if err := errors.Join(writer.file.Sync(), writer.file.Close()); err != nil {
		return 0, err
	}
	job := preparedMarkerPublication{key: key, temporary: writer.file.Name(), result: make(chan error, 1)}
	select {
	case cache.publishJobs <- job:
		return writer.bytes, <-job.result
	case <-cache.stop:
		return 0, errors.New("prepared marker cache stopped")
	}
}

func (cache *PreparedMarkerCache) publish(key, temporary string) error {
	info, err := os.Stat(temporary)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(cache.directory)
	if err != nil {
		return err
	}
	files := make([]os.FileInfo, 0, len(entries))
	total := info.Size()
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".package-") && entry.Name() != filepath.Base(temporary) {
			if old, err := entry.Info(); err == nil && time.Since(old.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(cache.directory, entry.Name()))
			}
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".block") || entry.Name() == key+".block" {
			continue
		}
		item, err := entry.Info()
		if err != nil {
			return err
		}
		if item.Mode().IsRegular() {
			total += item.Size()
			files = append(files, item)
		}
	}
	sort.Slice(files, func(first, second int) bool { return files[first].ModTime().Before(files[second].ModTime()) })
	for _, file := range files {
		if total <= preparedMarkerBudget {
			break
		}
		if err := os.Remove(filepath.Join(cache.directory, file.Name())); err != nil {
			return err
		}
		total -= file.Size()
	}
	return os.Rename(temporary, filepath.Join(cache.directory, key+".block"))
}

func ReadPreparedMarkerBlock(reader io.Reader) (PreparedMarkerBlock, error) {
	var header [preparedMarkerHeader]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return PreparedMarkerBlock{}, err
	}
	rawBytes := binary.BigEndian.Uint32(header[17:21])
	length := binary.BigEndian.Uint32(header[21:25])
	if (header[0] != PreparedMarker && header[0] != PreparedMarkers && header[0] != PreparedSummary) || length > 5<<20 || rawBytes > 4<<20 {
		return PreparedMarkerBlock{}, errors.New("invalid prepared marker block length or kind")
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return PreparedMarkerBlock{}, err
	}
	digest := preparedMarkerDigest(header[:25], payload)
	if !bytes.Equal(header[25:], digest[:]) {
		return PreparedMarkerBlock{}, errors.New("invalid prepared marker block checksum")
	}
	return PreparedMarkerBlock{Kind: header[0], Date: int64(binary.BigEndian.Uint64(header[1:9])),
		ID: int64(binary.BigEndian.Uint64(header[9:17])), RawBytes: int(rawBytes), Payload: payload}, nil
}

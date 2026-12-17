package webdelivery

import (
	"bytes"
	"compress/gzip"
	"container/list"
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
const preparedMarkerPlain = 0x80
const preparedMarkerMemoryFileLimit = 512 << 10
const preparedMarkerHeader = 25 + sha256.Size

type PreparedMarkerBlock struct {
	Kind     byte
	Date, ID int64
	RawBytes int
	Plain    bool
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
	allocated         int64
}

// PreparedMarkerCache owns bounded RAM packages and reads compatible packages
// left by previous versions. Only the cache goroutine mutates the index.
type PreparedMarkerCache struct {
	directory string
	stop      <-chan struct{}
	budget    int64
	request   chan preparedMarkerRequest
	release   chan string
	lookup    chan preparedMarkerMemoryRequest
	remember  chan preparedMarkerMemoryEntry
	stats     chan chan PreparedMarkerCacheStats
}

func NewPreparedMarkerCache(directory string, budget int64, stop <-chan struct{}) *PreparedMarkerCache {
	cache := &PreparedMarkerCache{
		directory: directory,
		stop:      stop,
		budget:    budget,
		request:   make(chan preparedMarkerRequest),
		release:   make(chan string),
		lookup:    make(chan preparedMarkerMemoryRequest),
		remember:  make(chan preparedMarkerMemoryEntry),
		stats:     make(chan chan PreparedMarkerCacheStats),
	}
	go cache.run()
	go cache.pruneLegacyDisk()
	return cache
}

func (cache *PreparedMarkerCache) run() {
	pending := make(map[string]chan struct{})
	memory := make(map[string]*list.Element)
	lru := list.New()
	var memoryBytes int64
	var evictions uint64
	evict := func(element *list.Element) {
		entry := element.Value.(preparedMarkerMemoryEntry)
		memoryBytes -= entry.allocated
		delete(memory, entry.key)
		lru.Remove(element)
	}
	reservation := cache.buildReservation()
	trim := func() {
		for memoryBytes+int64(len(pending))*reservation > cache.budget || lru.Len() > 16384 {
			evict(lru.Back())
			evictions++
		}
	}
	for {
		select {
		case <-cache.stop:
			for _, fence := range pending {
				close(fence)
			}
			return
		case reply := <-cache.stats:
			reply <- PreparedMarkerCacheStats{cache.budget, memoryBytes, int64(len(pending)) * reservation, lru.Len(), evictions}
		case request := <-cache.lookup:
			if element := memory[request.key]; element != nil {
				lru.MoveToFront(element)
				request.reply <- element.Value.(preparedMarkerMemoryEntry).packageBytes
			} else {
				request.reply <- ""
			}
		case entry := <-cache.remember:
			if previous := memory[entry.key]; previous != nil {
				evict(previous)
			}
			if entry.packageBytes == "" || entry.allocated > cache.budget {
				continue
			}
			memory[entry.key] = lru.PushFront(entry)
			memoryBytes += entry.allocated
			trim()
		case request := <-cache.request:
			if existing := pending[request.key]; existing != nil {
				request.fence <- existing
			} else if len(pending) >= 4 {
				// A full cache lane leaves other requests on the live path.
				close(request.fence)
			} else {
				pending[request.key] = make(chan struct{})
				trim()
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
	if cache.budget == 0 {
		return nil, nil
	}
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

type PreparedMarkerCacheStats struct {
	Budget, Bytes, Reserved int64
	Entries                 int
	Evictions               uint64
}

func (cache *PreparedMarkerCache) Enabled() bool { return cache.budget > 0 }

func (cache *PreparedMarkerCache) Stats() PreparedMarkerCacheStats {
	reply := make(chan PreparedMarkerCacheStats, 1)
	select {
	case cache.stats <- reply:
		return <-reply
	case <-cache.stop:
		return PreparedMarkerCacheStats{}
	}
}

func (cache *PreparedMarkerCache) LookupMetadata(key string) string {
	if cache.budget == 0 {
		return ""
	}
	reply := make(chan string, 1)
	select {
	case cache.lookup <- preparedMarkerMemoryRequest{key: "summary:" + key, reply: reply}:
		return <-reply
	case <-cache.stop:
		return ""
	}
}

func (cache *PreparedMarkerCache) StoreMetadata(key, summary string) {
	if cache.budget != 0 {
		cache.rememberEntry(preparedMarkerMemoryEntry{key: "summary:" + key, packageBytes: summary, allocated: int64(len(summary) + len(key) + 128)})
	}
}

type PreparedMarkerReader struct {
	io.Reader
	file   *os.File
	memory bool
}

func (reader *PreparedMarkerReader) InMemory() bool { return reader.memory }

func (reader *PreparedMarkerReader) Close() error {
	if reader.file == nil {
		return nil
	}
	return reader.file.Close()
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
	root, err := os.OpenRoot(cache.directory)
	if err != nil {
		return nil, err
	}
	file, openErr := root.Open(key + ".block")
	if err := errors.Join(openErr, root.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > preparedMarkerLimit {
		return nil, errors.Join(errors.New("invalid prepared marker file"), err, file.Close())
	}
	if info.Size() <= preparedMarkerMemoryFileLimit {
		contents, err := io.ReadAll(io.LimitReader(file, preparedMarkerMemoryFileLimit+1))
		if err != nil || int64(len(contents)) != info.Size() {
			return nil, errors.Join(errors.New("cannot load prepared marker file"), err, file.Close())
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
			cache.rememberEntry(preparedMarkerMemoryEntry{key: key, packageBytes: string(encoded), allocated: int64(len(encoded))})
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
	root, err := os.OpenRoot(cache.directory)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	name := key + ".block"
	current, err := root.Stat(name)
	if err == nil && os.SameFile(opened, current) {
		_ = root.Remove(name)
	}
}

type PreparedMarkerWriter struct {
	contents strings.Builder
	limit    int
}

// Reserve for builder capacity as well as payload before admitting a build.
func (cache *PreparedMarkerCache) buildReservation() int64 {
	return min(cache.budget/8, 2*preparedMarkerLimit)
}

func (cache *PreparedMarkerCache) Create() *PreparedMarkerWriter {
	if cache.budget <= 0 {
		return nil
	}
	return &PreparedMarkerWriter{limit: int(min(cache.buildReservation()/2, preparedMarkerLimit))}
}

func (writer *PreparedMarkerWriter) Add(kind byte, date, id int64, source string) error {
	size := len(source)
	if size > 4<<20 || writer.contents.Len()+preparedMarkerHeader+size > writer.limit {
		return errors.New("prepared marker package exceeds limit")
	}
	var header [preparedMarkerHeader]byte
	header[0] = kind | preparedMarkerPlain
	if _, err := binary.Encode(header[1:17], binary.BigEndian, []int64{date, id}); err != nil {
		return err
	}
	// #nosec G115 -- size is a string length bounded to 4 MiB above.
	payloadSize := uint32(size)
	binary.BigEndian.PutUint32(header[17:21], payloadSize)
	binary.BigEndian.PutUint32(header[21:25], payloadSize)
	writer.contents.Write(header[:])
	writer.contents.WriteString(source)
	return nil
}

// Commit hands the immutable serialized package to the cache owner.
func (cache *PreparedMarkerCache) Commit(key string, writer *PreparedMarkerWriter) int {
	contents := writer.contents.String()
	cache.rememberEntry(preparedMarkerMemoryEntry{key: key, packageBytes: contents, allocated: int64(writer.contents.Cap())})
	return len(contents)
}

func preparedMarkerDigest(header, payload []byte) [sha256.Size]byte {
	digest := sha256.New()
	digest.Write(header)
	digest.Write(payload)
	var result [sha256.Size]byte
	digest.Sum(result[:0])
	return result
}

// Old disk packages remain reusable. Since new revisions are only stored in RAM,
// a startup pass suffices to age out and bound the legacy directory.
func (cache *PreparedMarkerCache) pruneLegacyDisk() {
	entries, err := os.ReadDir(cache.directory)
	if err != nil {
		return
	}
	var files []os.FileInfo
	var total int64
	for _, entry := range entries {
		select {
		case <-cache.stop:
			return
		default:
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".package-") {
			if time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(cache.directory, entry.Name()))
			}
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".block") {
			continue
		}
		total += info.Size()
		files = append(files, info)
	}
	sort.Slice(files, func(first, second int) bool { return files[first].ModTime().Before(files[second].ModTime()) })
	for _, file := range files {
		if total <= preparedMarkerBudget && time.Since(file.ModTime()) <= 7*24*time.Hour {
			break
		}
		if os.Remove(filepath.Join(cache.directory, file.Name())) == nil {
			total -= file.Size()
		}
	}
}

func ReadPreparedMarkerBlock(reader *PreparedMarkerReader) (PreparedMarkerBlock, error) {
	var header [preparedMarkerHeader]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return PreparedMarkerBlock{}, err
	}
	rawBytes := binary.BigEndian.Uint32(header[17:21])
	length := binary.BigEndian.Uint32(header[21:25])
	kind := header[0] &^ preparedMarkerPlain
	plain := header[0]&preparedMarkerPlain != 0
	if plain && !reader.InMemory() {
		return PreparedMarkerBlock{}, errors.New("invalid uncompressed disk marker block")
	}
	if (kind != PreparedMarker && kind != PreparedMarkers && kind != PreparedSummary) || length > 5<<20 || rawBytes > 4<<20 {
		return PreparedMarkerBlock{}, errors.New("invalid prepared marker block length or kind")
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return PreparedMarkerBlock{}, err
	}
	if !plain {
		digest := preparedMarkerDigest(header[:25], payload)
		if !bytes.Equal(header[25:], digest[:]) {
			return PreparedMarkerBlock{}, errors.New("invalid prepared marker block checksum")
		}
	}
	var position [2]int64
	if _, err := binary.Decode(header[1:17], binary.BigEndian, position[:]); err != nil {
		return PreparedMarkerBlock{}, err
	}
	block := PreparedMarkerBlock{Kind: kind, Plain: plain, Date: position[0],
		ID: position[1], RawBytes: int(rawBytes), Payload: payload}
	if kind != PreparedSummary {
		decoded, err := preparedMarkerPayload(block)
		if err != nil {
			return PreparedMarkerBlock{}, err
		}
		block.Payload = decoded
		block.Plain = true
	} else if len(payload) != int(rawBytes) {
		return PreparedMarkerBlock{}, errors.New("invalid prepared marker summary size")
	}
	return block, nil
}

func preparedMarkerPayload(block PreparedMarkerBlock) ([]byte, error) {
	payload := block.Payload
	if !block.Plain {
		decoded, err := gzip.NewReader(bytes.NewReader(block.Payload))
		if err != nil {
			return nil, err
		}
		payload, err = io.ReadAll(io.LimitReader(decoded, int64(block.RawBytes)+1))
		if err := errors.Join(err, decoded.Close()); err != nil {
			return nil, err
		}
	}
	if len(payload) != block.RawBytes {
		return nil, errors.New("invalid prepared marker payload size")
	}
	return payload, nil
}

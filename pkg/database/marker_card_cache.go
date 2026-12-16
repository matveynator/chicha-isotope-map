package database

import "container/list"

type markerCardPayload struct {
	terrain string
	weather string
}

type markerCardCacheKey struct {
	revision string
	key      string
}

type markerCardCacheEntry struct {
	key     markerCardCacheKey
	payload markerCardPayload
}

type markerCardCacheRequest struct {
	keys  []markerCardCacheKey
	reply chan markerCardCacheReply
}

type markerCardCacheReply struct {
	hits                      map[string]markerCardPayload
	bytes, entries, evictions uint64
}

// MarkerCardCache retains encoded records, including confirmed absences, for a
// validated dataset revision. Each consumer decodes its own popup projection.
type MarkerCardCache struct {
	stop    <-chan struct{}
	lookups chan markerCardCacheRequest
	stores  chan []markerCardCacheEntry
}

const markerCardCacheBytes = 32 << 20

func NewMarkerCardCache(stop <-chan struct{}) *MarkerCardCache {
	cache := &MarkerCardCache{stop, make(chan markerCardCacheRequest), make(chan []markerCardCacheEntry)}
	go cache.run()
	return cache
}

func (cache *MarkerCardCache) run() {
	entries := make(map[markerCardCacheKey]*list.Element)
	lru := list.New()
	var bytes int
	var evictions uint64
	weight := func(entry markerCardCacheEntry) int {
		return len(entry.key.revision) + len(entry.key.key) + len(entry.payload.terrain) + len(entry.payload.weather) + 160
	}
	remove := func(element *list.Element) {
		entry := element.Value.(markerCardCacheEntry)
		bytes -= weight(entry)
		delete(entries, entry.key)
		lru.Remove(element)
	}
	for {
		select {
		case <-cache.stop:
			return
		case request := <-cache.lookups:
			hits := make(map[string]markerCardPayload)
			for _, key := range request.keys {
				if element := entries[key]; element != nil {
					lru.MoveToFront(element)
					hits[key.key] = element.Value.(markerCardCacheEntry).payload
				}
			}
			request.reply <- markerCardCacheReply{hits, uint64(bytes), uint64(lru.Len()), evictions}
		case batch := <-cache.stores:
			for _, entry := range batch {
				if weight(entry) > markerCardCacheBytes {
					continue
				}
				if previous := entries[entry.key]; previous != nil {
					remove(previous)
				}
				entries[entry.key] = lru.PushFront(entry)
				bytes += weight(entry)
				for bytes > markerCardCacheBytes || lru.Len() > 65536 {
					remove(lru.Back())
					evictions++
				}
			}
		}
	}
}

func (cache *MarkerCardCache) lookup(revision string, keys []string, stop <-chan struct{}) markerCardCacheReply {
	request := markerCardCacheRequest{keys: make([]markerCardCacheKey, 0, len(keys)), reply: make(chan markerCardCacheReply, 1)}
	for _, key := range keys {
		request.keys = append(request.keys, markerCardCacheKey{revision, key})
	}
	select {
	case cache.lookups <- request:
		return <-request.reply
	case <-cache.stop:
	case <-stop:
	}
	return markerCardCacheReply{}
}

func (cache *MarkerCardCache) store(entries []markerCardCacheEntry, stop <-chan struct{}) {
	select {
	case cache.stores <- entries:
	case <-cache.stop:
	case <-stop:
	}
}

package dem

import (
	"container/list"
	"context"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/profiler"
)

const rasterCacheBudget = 256 << 20

type rasterPriority int

const (
	rasterMaintenance rasterPriority = iota
	rasterEnrichment
	rasterInteractive
)

type rasterCache struct {
	directory string
	stop      <-chan struct{}
	writes    chan cacheFile
	model     Model
	requests  chan rasterRequest
	geoid     chan<- geoidRequest
	done      <-chan struct{}
}

type rasterRequest struct {
	name     string
	source   rasterSource
	priority rasterPriority
	session  <-chan struct{}
	reply    chan rasterResult
	trace    context.Context
}

type rasterResult struct {
	samples raster
	err     error
}

type rasterLoad struct {
	source   rasterSource
	result   rasterResult
	priority rasterPriority
}

type pendingRaster struct {
	waiters []rasterRequest
	started bool
}

type rasterEntry struct {
	source rasterSource
	raster raster
}

func startRasterCache(stop <-chan struct{}, directory string, model Model, logf func(string, ...any)) rasterCache {
	done := make(chan struct{})
	cache := rasterCache{directory: directory, model: model, stop: stop, writes: make(chan cacheFile, 8),
		requests: make(chan rasterRequest), geoid: startTerrainGeoid(stop, directory, model), done: done}
	writesDone := make(chan struct{})
	go func() {
		defer close(writesDone)
		writeDEMCache(stop, cache.writes)
	}()
	go func() {
		defer close(done)
		cache.serve(stop, logf)
		<-writesDone
	}()
	return cache
}

func (cache rasterCache) load(session <-chan struct{}, name string, priority rasterPriority, trace context.Context) (raster, error) {
	source, err := localRasterSource(cache.directory, name, cache.model)
	if err != nil {
		return raster{}, err
	}
	reply := make(chan rasterResult, 1)
	select {
	case cache.requests <- rasterRequest{name, source, priority, session, reply, trace}:
	case <-session:
		return raster{}, context.Canceled
	case <-cache.done:
		return raster{}, context.Canceled
	}
	select {
	case loaded := <-reply:
		return loaded.samples, loaded.err
	case <-session:
		return raster{}, context.Canceled
	case <-cache.done:
		return raster{}, context.Canceled
	}
}

// The owner holds the LRU and the in-flight requests. File reads and conversion
// run outside the owner. One slot is reserved for interactive work and one
// background slot remains available during sustained interactive traffic.
func (cache rasterCache) serve(stop <-chan struct{}, logf func(string, ...any)) {
	lru := list.New()
	entries := make(map[rasterSource]*list.Element)
	pending := make(map[rasterSource]*pendingRaster)
	finished := make(chan rasterLoad, 2)
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		if logf != nil && cache.model == SRTM90 {
			prepareSRTM90(stop, cache.directory, cache, logf)
		}
	}()
	var cacheBytes int
	var interactive, background bool
	for {
		for source, job := range pending {
			if job.started {
				continue
			}
			priority := rasterMaintenance
			var selected rasterRequest
			active := false
			for _, request := range job.waiters {
				if !cancelled(stop, request.session) && (!active || request.priority > priority) {
					priority, selected, active = request.priority, request, true
				}
			}
			if !active {
				delete(pending, source)
				continue
			}
			if priority == rasterInteractive {
				if interactive {
					continue
				}
				interactive = true
			} else {
				if background {
					continue
				}
				background = true
			}
			job.started = true
			go func(request rasterRequest) {
				finished <- rasterLoad{request.source, cache.read(request), request.priority}
			}(selected)
		}
		select {
		case <-stop:
			// Cache waiters receive stop independently through their session.
			for interactive || background {
				result := <-finished
				if result.priority == rasterInteractive {
					interactive = false
				} else {
					background = false
				}
			}
			<-maintenanceDone
			return
		case request := <-cache.requests:
			if existing := entries[request.source]; existing != nil {
				lru.MoveToFront(existing)
				profiler.Count(request.trace, "dem/raster-hit", 1)
				profiler.Count(request.trace, "dem/raster-cache-bytes", uint64(cacheBytes))
				request.reply <- rasterResult{samples: existing.Value.(rasterEntry).raster}
			} else if job := pending[request.source]; job != nil {
				profiler.Count(request.trace, "dem/raster-inflight-reused", 1)
				job.waiters = append(job.waiters, request)
			} else {
				profiler.Count(request.trace, "dem/raster-miss", 1)
				pending[request.source] = &pendingRaster{waiters: []rasterRequest{request}}
			}
		case loaded := <-finished:
			job := pending[loaded.source]
			delete(pending, loaded.source)
			if loaded.priority == rasterInteractive {
				interactive = false
			} else {
				background = false
			}
			cacheable := false
			for _, request := range job.waiters {
				if !cancelled(stop, request.session) {
					cacheable = cacheable || request.priority != rasterMaintenance
					request.reply <- loaded.result
				}
			}
			size := len(loaded.result.samples.samples)
			if cacheable && loaded.result.err == nil && size <= rasterCacheBudget {
				for cacheBytes+size > rasterCacheBudget {
					evicted := lru.Remove(lru.Back()).(rasterEntry)
					delete(entries, evicted.source)
					cacheBytes -= len(evicted.raster.samples)
					profiler.Count(job.waiters[0].trace, "dem/raster-eviction", 1)
				}
				entries[loaded.source] = lru.PushFront(rasterEntry{loaded.source, loaded.result.samples})
				cacheBytes += size
				profiler.Count(job.waiters[0].trace, "dem/raster-cache-bytes", uint64(cacheBytes))
			}
		}
	}
}

type cacheFile struct {
	path, contents string
}

func (cache rasterCache) prepare(path, contents string, maintenance bool) {
	file := cacheFile{path, contents}
	if maintenance {
		select {
		case cache.writes <- file:
		case <-cache.stop:
		}
		return
	}
	select {
	case cache.writes <- file:
	default:
	}
}

func writeDEMCache(stop <-chan struct{}, writes <-chan cacheFile) {
	for {
		select {
		case file := <-writes:
			_ = writeCacheFile(file.path, file.contents)
		case <-stop:
			for {
				select {
				case file := <-writes:
					_ = writeCacheFile(file.path, file.contents)
				default:
					return
				}
			}
		}
	}
}

func (cache rasterCache) read(request rasterRequest) rasterResult {
	start := time.Now()
	var samples raster
	var err error
	if cache.model == SRTM90 {
		rawPath := rawSRTM90Path(request.source.path)
		var raw string
		var rawHit bool
		raw, rawHit, err = loadSRTM90(request.source.path, request.name, rawPath)
		if err == nil {
			samples = srtm90Raster(raw)
			if rawHit {
				profiler.Count(request.trace, "dem/raw-read", 1)
			} else {
				profiler.Count(request.trace, "dem/zip-decompress", 1)
				profiler.Count(request.trace, "dem/zip-decompress-bytes", uint64(len(raw)))
				cache.prepare(rawPath, samples.samples, request.priority == rasterMaintenance)
			}
		}
	} else {
		samples, err = readTile(request.source.path, request.name, cache.model)
	}
	profiler.Stage(request.trace, "dem/raster-load", start, time.Since(start))
	if err != nil {
		profiler.Count(request.trace, "dem/raster-error", 1)
	} else {
		profiler.Count(request.trace, "dem/raster-loaded-bytes", uint64(len(samples.samples)))
	}
	return rasterResult{samples, err}
}

package dem

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type derivedHeightmap struct {
	path     string
	size     int64
	modified time.Time
}

// The disk writer accounts for raw HGT files and derived heightmaps together.
// Source archives, native DEM tiles and geoid files are outside this cache.
func writeDEMCache(stop <-chan struct{}, directory string, writes <-chan cacheFile, spaceAvailable func(string, uint64) bool, logf func(string, ...any)) {
	var rawBytes, storedHeightmapBytes int64
	rawFiles := make(map[string]int64)
	entries, _ := os.ReadDir(directory)
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".hgt")
		if !ok {
			continue
		}
		if _, _, err := tileOrigin(name); err != nil {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if archive, err := os.Stat(path + ".zip"); err == nil && archive.Mode().IsRegular() {
			rawFiles[path] = info.Size()
			rawBytes += info.Size()
		}
	}
	heightmaps := make(map[string]int64)
	var existing []derivedHeightmap
	heightmapRoot := filepath.Join(directory, ".heightmaps")
	_ = filepath.WalkDir(heightmapRoot, func(path string, entry fs.DirEntry, err error) error {
		if cancelled(stop, nil) {
			return fs.SkipAll
		}
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".bin" {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			heightmaps[path] = info.Size()
			storedHeightmapBytes += info.Size()
			existing = append(existing, derivedHeightmap{path, info.Size(), info.ModTime()})
		}
		return nil
	})
	sort.Slice(existing, func(first, second int) bool { return existing[first].modified.Before(existing[second].modified) })
	for _, tile := range existing {
		if cancelled(stop, nil) {
			return
		}
		if storedHeightmapBytes <= derivedHeightmapBudget && rawBytes+storedHeightmapBytes <= derivedDEMCacheBudget {
			break
		}
		if os.Remove(tile.path) == nil {
			storedHeightmapBytes -= tile.size
			delete(heightmaps, tile.path)
		}
	}
	if logf != nil {
		logf("DEM disk cache: %d raw HGT bytes, %d heightmap bytes, %d budget bytes", rawBytes, storedHeightmapBytes, derivedDEMCacheBudget)
	}
	write := func(file cacheFile) {
		size := int64(len(file.contents))
		if filepath.Dir(file.path) == directory && strings.HasSuffix(file.path, ".hgt") {
			next := rawBytes - rawFiles[file.path] + size
			if next <= derivedDEMCacheBudget-derivedHeightmapBudget || size <= rawFiles[file.path] {
				if writeCacheFile(file.path, file.contents, spaceAvailable) == nil {
					rawBytes = next
					rawFiles[file.path] = size
				}
			}
			return
		}
		next := storedHeightmapBytes - heightmaps[file.path] + size
		if next <= derivedHeightmapBudget && (rawBytes+next <= derivedDEMCacheBudget || size <= heightmaps[file.path]) {
			if writeCacheFile(file.path, file.contents, spaceAvailable) == nil {
				storedHeightmapBytes = next
				heightmaps[file.path] = size
			}
		}
	}
	for {
		select {
		case file := <-writes:
			write(file)
		case <-stop:
			for {
				select {
				case file := <-writes:
					write(file)
				default:
					return
				}
			}
		}
	}
}

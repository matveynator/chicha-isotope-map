package dem

import (
	"archive/zip"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const srtm90Side = 1201
const srtm90Bytes = srtm90Side * srtm90Side * 2
const diskReserve uint64 = 8 << 30
const derivedDEMCacheBudget int64 = 32 << 30
const derivedHeightmapBudget int64 = 2 << 30

type rasterSource struct {
	path     string
	size     int64
	modified int64
}

func localRasterSource(directory, name string, model Model) (rasterSource, error) {
	path := filepath.Join(directory, tileFilename(name, model))
	info, err := os.Stat(path)
	if err != nil {
		return rasterSource{}, err
	}
	if !info.Mode().IsRegular() {
		return rasterSource{}, fmt.Errorf("DEM source is not a regular file: %s", path)
	}
	return rasterSource{path, info.Size(), info.ModTime().UnixNano()}, nil
}

// Keep the source archive for older installations and use its ZIP CRC to
// validate the raw HGT. Both representations must describe the same samples.
func loadSRTM90(archivePath, name, prepared string) (samples string, rawHit bool, err error) {
	// #nosec G304 -- path is a generated tile filename or private temporary download.
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", false, err
	}
	defer func() { err = errors.Join(err, archive.Close()) }()
	for _, entry := range archive.File {
		// Some SRTM v2.1 archives use lowercase coordinate names.
		if !strings.EqualFold(path.Base(entry.Name), name+".hgt") {
			continue
		}
		if entry.UncompressedSize64 != srtm90Bytes {
			return "", false, fmt.Errorf("invalid SRTM90 tile size: %s", name)
		}
		if prepared != "" {
			if file, openErr := os.Open(prepared); openErr == nil { // #nosec G304 -- generated sibling of the source.
				raw, readErr := readSRTM90Samples(file, entry.CRC32, name)
				if errors.Join(readErr, file.Close()) == nil {
					return raw, true, nil
				}
			}
		}
		reader, openErr := entry.Open()
		if openErr != nil {
			return "", false, openErr
		}
		samples, err = readSRTM90Samples(reader, entry.CRC32, name)
		return samples, false, errors.Join(err, reader.Close())
	}
	return "", false, fmt.Errorf("DEM archive lacks elevation raster for %s", name)
}

func readSRTM90Samples(reader io.Reader, checksum uint32, name string) (string, error) {
	var samples strings.Builder
	samples.Grow(srtm90Bytes)
	digest := crc32.NewIEEE()
	if _, err := io.CopyN(io.MultiWriter(&samples, digest), reader, srtm90Bytes); err != nil {
		return "", err
	}
	var trailing [1]byte
	if count, err := io.ReadFull(reader, trailing[:]); count != 0 || !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("invalid SRTM90 tile %s: unexpected trailing data or checksum failure (%v)", name, err)
	}
	if digest.Sum32() != checksum {
		return "", zip.ErrChecksum
	}
	return samples.String(), nil
}

func writeCacheFile(path, contents string, spaceAvailable func(string, uint64) bool) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	requiredBytes := diskReserve + uint64(len(contents))
	if !spaceAvailable(directory, requiredBytes) {
		return fmt.Errorf("DEM cache requires %d free bytes in %s", requiredBytes, directory)
	}
	file, err := os.CreateTemp(directory, ".dem-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = io.WriteString(file, contents)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func rawSRTM90Path(archive string) string { return strings.TrimSuffix(archive, ".zip") }

func prepareSRTM90(stop <-chan struct{}, directory string, cache rasterCache, logf func(string, ...any)) {
	// This inventory runs independently of startup and works with completed
	// catalogues, including offline installations.
	files, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	var names []string
	var compressed, preparedBytes int64
	for _, file := range files {
		name, ok := strings.CutSuffix(file.Name(), ".hgt.zip")
		if _, _, err := tileOrigin(name); !ok || err != nil {
			continue
		}
		if info, err := file.Info(); err == nil && info.Mode().IsRegular() {
			compressed += info.Size()
			rawPath := rawSRTM90Path(filepath.Join(directory, file.Name()))
			if raw, err := os.Stat(rawPath); err == nil && raw.Mode().IsRegular() {
				preparedBytes += raw.Size()
				if raw.Size() == srtm90Bytes {
					continue
				}
			}
			names = append(names, name)
		}
	}
	if logf != nil {
		logf("DEM srtm90 inventory: %d compressed bytes, %d prepared bytes, %d tiles to prepare", compressed, preparedBytes, len(names))
	}
	for _, name := range names {
		if cancelled(stop, nil) || preparedBytes+srtm90Bytes > derivedDEMCacheBudget-derivedHeightmapBudget ||
			!diskSpaceAvailable(directory, diskReserve+srtm90Bytes) {
			return
		}
		archive := filepath.Join(directory, tileFilename(name, SRTM90))
		if info, err := os.Stat(rawSRTM90Path(archive)); err == nil && info.Mode().IsRegular() && info.Size() == srtm90Bytes {
			continue
		}
		if _, err := cache.load(stop, name, rasterMaintenance, nil); err == nil {
			preparedBytes += srtm90Bytes
		}
		select {
		case <-stop:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Precompress prepares the representations embedded by release builds.
package main

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/matveynator/chicha-isotope-map/pkg/webdelivery"
)

func main() {
	const sourceDirectory = "public_html"
	source, err := os.OpenRoot(sourceDirectory)
	if err != nil {
		log.Fatal(err)
	}
	defer source.Close()
	compressedDirectory := filepath.Join(sourceDirectory, webdelivery.Precompressed)
	destination, err := os.OpenRoot(compressedDirectory)
	if err != nil {
		log.Fatal(err)
	}
	defer destination.Close()
	generated := make(map[string]bool)
	if err := fs.WalkDir(source.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == webdelivery.Precompressed {
			return fs.SkipDir
		}
		if entry.IsDir() || !webdelivery.Compressible(name) {
			return nil
		}
		contents, err := fs.ReadFile(source.FS(), name)
		if err != nil {
			return err
		}
		output, err := compressAsset(contents, destination, compressedDirectory)
		if err == nil {
			generated[output] = true
		}
		return err
	}); err != nil {
		log.Fatal(err)
	}
	entries, err := fs.ReadDir(destination.FS(), ".")
	if err != nil {
		log.Fatal(err)
	}
	for _, entry := range entries {
		fingerprint, correctSuffix := strings.CutSuffix(entry.Name(), ".gz")
		if entry.IsDir() || generated[entry.Name()] || !correctSuffix || len(fingerprint) != 64 {
			continue
		}
		if _, err := hex.DecodeString(fingerprint); err != nil {
			continue
		}
		if err := destination.Remove(entry.Name()); err != nil {
			log.Fatal(err)
		}
	}
}

func compressAsset(contents []byte, destination *os.Root, directory string) (string, error) {
	checksum := sha256.Sum256(contents)
	filename := hex.EncodeToString(checksum[:]) + ".gz"
	// A temporary file prevents a failed generation from leaving a valid-looking sidecar.
	output, err := os.CreateTemp(directory, "gzip-*")
	if err != nil {
		return "", err
	}
	temporaryName := filepath.Base(output.Name())
	defer destination.Remove(temporaryName)
	writer := gzip.NewWriter(output)
	_, writeErr := writer.Write(contents)
	gzipErr := writer.Close()
	fileErr := output.Close()
	if err := errors.Join(writeErr, gzipErr, fileErr); err != nil {
		return "", err
	}
	return filename, destination.Rename(temporaryName, filename)
}

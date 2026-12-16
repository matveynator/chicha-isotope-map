package webdelivery

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestPreparedMarkerCacheCoalescesAndReusesSerializedPackage(t *testing.T) {
	directory := t.TempDir()
	cache := NewPreparedMarkerCache(directory, 512<<20, t.Context().Done())
	key := strings.Repeat("a", 64)
	_, release := cache.Claim(key, t.Context().Done())
	if release == nil {
		t.Fatal("first producer was not admitted")
	}
	fence, duplicate := cache.Claim(key, t.Context().Done())
	if fence == nil || duplicate != nil {
		t.Fatal("duplicate producer was not coalesced")
	}
	packageWriter := cache.Create()
	const marker = `{"id":42,"lat":12.345678901234}`
	if err := packageWriter.Add(PreparedMarker, 6789, 42, marker); err != nil {
		t.Fatal(err)
	}
	if err := packageWriter.Add(PreparedSummary, 0, 0, `{"visibleCount":1}`); err != nil {
		t.Fatal(err)
	}
	if cache.Commit(key, packageWriter) == 0 {
		t.Fatal("empty package")
	}
	release()
	<-fence
	reader, err := cache.Open(key)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	block, err := ReadPreparedMarkerBlock(reader)
	if err != nil || !reader.InMemory() || !block.Plain || block.Date != 6789 || block.ID != 42 || string(block.Payload) != marker {
		t.Fatalf("cached marker = %+v, %v", block, err)
	}
	if summary, err := ReadPreparedMarkerBlock(reader); err != nil || summary.Kind != PreparedSummary {
		t.Fatalf("cached summary = %+v, %v", summary, err)
	}
	if _, err := ReadPreparedMarkerBlock(reader); err != io.EOF {
		t.Fatalf("package end = %v", err)
	}
	if files, err := os.ReadDir(directory); err != nil || len(files) != 0 {
		t.Fatalf("RAM cache wrote files: %v, %v", files, err)
	}
}

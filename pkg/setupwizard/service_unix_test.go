//go:build !windows

package setupwizard

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestUnixServiceDefinitionUsesItsOwnInstance(t *testing.T) {
	for _, platform := range []string{"systemd", "darwin", "freebsd", "netbsd", "openbsd", "OpenRC", "SysVinit"} {
		t.Run(platform, func(t *testing.T) {
			first, err := resolveServicePaths(8765)
			if err != nil {
				t.Fatal(err)
			}
			second, err := resolveServicePaths(443)
			if err != nil {
				t.Fatal(err)
			}
			primary, err := unixServiceDefinition(platform, first)
			if err != nil {
				t.Fatal(err)
			}
			https, err := unixServiceDefinition(platform, second)
			if err != nil {
				t.Fatal(err)
			}
			if primary.file == https.file || first.data == second.data {
				t.Fatal("two ports resolved to the same service or data directory")
			}
			if !strings.Contains(https.definition, second.binary) || !strings.Contains(https.definition, strconv.Itoa(second.port)) {
				t.Fatalf("definition does not start the HTTPS instance: %s", https.definition)
			}
		})
	}
}

func TestReadInstalledDefaultsPreservesCredentialsAndPaths(t *testing.T) {
	paths := servicePaths{settings: filepath.Join(t.TempDir(), "service.json")}
	content := []byte(`{"Port":8765,"DBType":"pgx","DBConn":"postgres://db:secret@localhost/map","ArchivePath":"/srv/archive"}`)
	if err := writeServiceAsset(paths.settings, bytes.NewReader(content), 0o600); err != nil {
		t.Fatal(err)
	}
	defaults, err := readServiceDefaults(paths)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.DBType != "pgx" || defaults.DBConn != "postgres://db:secret@localhost/map" || defaults.ArchivePath != "/srv/archive" {
		t.Fatalf("stored configuration changed: %+v", defaults)
	}
}

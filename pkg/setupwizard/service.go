package setupwizard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

const applicationName = "chicha-isotope-map"

type servicePaths struct {
	port                  int
	binary, settings, log string
	data                  string
}

func serviceName(port int) string {
	return fmt.Sprintf("%s-%d", applicationName, port)
}

func resolveServicePaths(port int) (servicePaths, error) {
	if port < 1 || port > 65535 {
		return servicePaths{}, errors.New("port must be between 1 and 65535")
	}
	programRoot, dataRoot, executable, err := serviceRoots()
	if err != nil {
		return servicePaths{}, err
	}
	instance := strconv.Itoa(port)
	program := filepath.Join(programRoot, instance)
	data := filepath.Join(dataRoot, instance)
	return servicePaths{
		port: port, binary: filepath.Join(program, executable),
		settings: filepath.Join(program, "service.json"), log: filepath.Join(data, "service.log"), data: data,
	}, nil
}

func installService(platform string, paths servicePaths, settings Defaults) error {
	if settings.NeedCert && settings.Domain == "" {
		return errors.New("a domain is required for HTTPS")
	}
	if settings.DBType == "clickhouse" && settings.DBConn == "" {
		return errors.New("a ClickHouse connection URI is required")
	}
	if settings.DBPath != "" && !filepath.IsAbs(settings.DBPath) {
		absolute, err := filepath.Abs(settings.DBPath)
		if err != nil {
			return err
		}
		settings.DBPath = absolute
	}
	if settings.ArchivePath != "" && !filepath.IsAbs(settings.ArchivePath) {
		absolute, err := filepath.Abs(settings.ArchivePath)
		if err != nil {
			return err
		}
		settings.ArchivePath = absolute
	}
	if err := prepareServiceDirectories(paths); err != nil {
		return err
	}
	if err := prepareDBPath(settings.DBType, settings.DBPath); err != nil {
		return err
	}
	if err := prepareArchivePath(settings.ArchivePath); err != nil {
		return err
	}
	source, err := os.Executable()
	if err != nil {
		return err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	// The service owns a durable binary and private arguments. The downloader
	// can remove its temporary copy and database credentials stay out of service files.
	stored := Defaults{
		Port: settings.Port, Domain: settings.Domain, DBType: settings.DBType, DBPath: settings.DBPath,
		DBConn: settings.DBConn, SupportEmail: settings.SupportEmail, SafecastLive: settings.SafecastLive,
		ArchivePath: settings.ArchivePath,
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return configureService(platform, paths, func() error {
		if settings.ImportEnable && settings.ImportTGZURL != "" {
			importArgs := buildExecArgs(settings.Port, settings.Domain, settings.DBType, settings.DBPath,
				settings.DBConn, settings.SupportEmail, settings.SafecastLive, settings.ArchivePath, true, settings.ImportTGZURL)
			if err := importBeforeStart(source, paths.data, importArgs); err != nil {
				return fmt.Errorf("initial archive import: %w", err)
			}
		}

		info, err := os.Stat(paths.binary)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if info == nil || !sameExecutable(source, info) {
			// #nosec G304 -- source is the currently running installation executable.
			binary, err := os.Open(source)
			if err != nil {
				return err
			}
			defer binary.Close()
			if err := writeServiceAsset(paths.binary, binary, 0o700); err != nil {
				return fmt.Errorf("install binary: %w", err)
			}
		}
		return writeServiceAsset(paths.settings, bytes.NewReader(encoded), 0o600)
	})
}

func sameExecutable(source string, installed os.FileInfo) bool {
	info, err := os.Stat(source)
	return err == nil && os.SameFile(info, installed)
}

func writeServiceAsset(path string, contents io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".chicha-install-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, copyErr := io.Copy(file, contents)
	// #nosec G302 -- only native service definitions need public read or execute bits; private files use 0600/0700.
	if err := errors.Join(copyErr, file.Chmod(mode), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Uninstall removes service registration and leaves instance data available for reinstallation.
func Uninstall(port int) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	platform, err := detectServicePlatform()
	if err != nil {
		return err
	}
	paths, err := resolveServicePaths(port)
	if err != nil {
		return err
	}
	return uninstallService(platform, paths)
}

func readServiceDefaults(paths servicePaths) (Defaults, error) {
	// #nosec G304 -- the platform's service directory and validated port determine the path.
	encoded, err := os.ReadFile(paths.settings)
	if err != nil {
		return Defaults{}, err
	}
	var settings Defaults
	err = json.Unmarshal(encoded, &settings)
	return settings, err
}

// OpenRuntime loads the private settings and opens the persistent service log.
func OpenRuntime(port int) ([]string, *os.File, error) {
	paths, err := resolveServicePaths(port)
	if err != nil {
		return nil, nil, err
	}
	settings, err := readServiceDefaults(paths)
	if err != nil {
		return nil, nil, err
	}
	arguments := buildExecArgs(port, settings.Domain, settings.DBType, settings.DBPath,
		settings.DBConn, settings.SupportEmail, settings.SafecastLive, settings.ArchivePath, false, "")
	if err := os.Chdir(paths.data); err != nil {
		return nil, nil, err
	}
	// #nosec G304 -- the log lives in the same fixed per-service directory as the data.
	logFile, err := os.OpenFile(paths.log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	return arguments, logFile, err
}

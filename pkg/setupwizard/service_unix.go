//go:build !windows

package setupwizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func requireAdministrator() error {
	if os.Geteuid() != 0 {
		return errors.New("run this command as root")
	}
	return nil
}

func serviceRoots() (string, string, string, error) {
	data := "/var/db/chicha-isotope-map"
	if runtime.GOOS == "linux" {
		data = "/var/lib/chicha-isotope-map"
	}
	return filepath.Join(data, "service"), data, applicationName, nil
}

func prepareServiceDirectories(paths servicePaths) error {
	return os.MkdirAll(paths.data, 0o700)
}

func systemCommand(name string) string {
	for _, directory := range []string{"/sbin", "/bin", "/usr/sbin", "/usr/bin", "/usr/local/sbin", "/usr/local/bin"} {
		path := filepath.Join(directory, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path
		}
	}
	return ""
}

func detectServicePlatform() (string, error) {
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err == nil && systemCommand("systemctl") != "" {
			return "systemd", nil
		}
		if systemCommand("rc-service") != "" && systemCommand("rc-update") != "" {
			return "OpenRC", nil
		}
		if systemCommand("update-rc.d") != "" || systemCommand("chkconfig") != "" {
			return "SysVinit", nil
		}
	case "darwin", "freebsd", "netbsd", "openbsd":
		return runtime.GOOS, nil
	}
	return "", fmt.Errorf("no supported service manager found on %s", runtime.GOOS)
}

type unixService struct {
	file                     string
	definition               string
	active, stop, disable    serviceCommand
	enable, start, reload    serviceCommand
	settingsFile, enableFlag string
}

func configureService(platform string, paths servicePaths, installFiles func() error) error {
	service, err := unixServiceDefinition(platform, paths)
	if err != nil {
		return err
	}
	if _, err := os.Stat(service.file); err == nil {
		if _, err := os.Stat(paths.settings); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("existing service at %s uses an older installer; unregister it with --uninstall --port %d and reuse its database and archive paths", service.file, paths.port)
		} else if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := service.stopIfRunning(); err != nil {
		return err
	}
	if err := installFiles(); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if strings.HasPrefix(service.definition, "#!") {
		mode = 0o755
	}
	if err := writeServiceAsset(service.file, strings.NewReader(service.definition), mode); err != nil {
		return err
	}
	if service.settingsFile != "" {
		if err := writeServiceAsset(service.settingsFile, strings.NewReader(service.enableFlag+"=YES\n"), 0o644); err != nil {
			return err
		}
	}
	return runServiceCommands(service.reload, service.enable, service.start)
}

func uninstallService(platform string, paths servicePaths) error {
	service, err := unixServiceDefinition(platform, paths)
	if err != nil {
		return err
	}
	if _, err := os.Stat(service.file); errors.Is(err, os.ErrNotExist) {
		return runServiceCommands(service.reload)
	} else if err != nil {
		return err
	}
	if err := service.stopIfRunning(); err != nil {
		return err
	}
	if err := runServiceCommands(service.disable); err != nil {
		return err
	}
	if service.settingsFile != "" {
		if err := os.Remove(service.settingsFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(service.file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return runServiceCommands(service.reload)
}

func (service unixService) stopIfRunning() error {
	if _, err := os.Stat(service.file); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return stopRegisteredService(service)
}

func runServiceCommands(commands ...serviceCommand) error {
	for _, command := range commands {
		if len(command) > 0 {
			if err := command.run(); err != nil {
				return err
			}
		}
	}
	return nil
}

func unixServiceDefinition(platform string, paths servicePaths) (unixService, error) {
	name := serviceName(paths.port)
	port := strconv.Itoa(paths.port)
	switch platform {
	case "systemd":
		command := systemCommand("systemctl")
		unit := name + ".service"
		binary, err := quoteSystemdArgument(paths.binary)
		if err != nil {
			return unixService{}, err
		}
		return unixService{
			file: "/etc/systemd/system/" + unit,
			definition: fmt.Sprintf(`[Unit]
Description=Chicha Isotope Map (%s)
After=network.target

[Service]
Type=simple
ExecStart=%s --service-port %s
Restart=on-failure
UMask=0077

[Install]
WantedBy=multi-user.target
`, port, binary, port),
			stop: serviceCommand{command, "stop", unit}, disable: serviceCommand{command, "disable", unit},
			enable: serviceCommand{command, "enable", unit}, start: serviceCommand{command, "start", unit},
			reload: serviceCommand{command, "daemon-reload"},
		}, nil
	case "darwin":
		return launchdService(paths)
	case "openbsd":
		name = strings.ReplaceAll(name, "-", "_")
		command := "/usr/sbin/rcctl"
		return unixService{
			file: "/etc/rc.d/" + name,
			definition: fmt.Sprintf(`#!/bin/ksh
daemon="%s"
daemon_flags="--service-port %s"
. /etc/rc.d/rc.subr
rc_bg=YES
rc_cmd "$1"
`, paths.binary, port),
			active: serviceCommand{command, "check", name},
			stop:   serviceCommand{command, "stop", name}, disable: serviceCommand{command, "disable", name},
			enable: serviceCommand{command, "enable", name}, start: serviceCommand{command, "start", name},
		}, nil
	case "freebsd", "netbsd":
		return bsdService(platform, paths), nil
	case "OpenRC":
		service := systemCommand("rc-service")
		update := systemCommand("rc-update")
		return unixService{
			file: "/etc/init.d/" + name,
			definition: fmt.Sprintf(`#!/sbin/openrc-run
command="%s"
command_args="--service-port %s"
command_background=yes
pidfile="/run/%s.pid"
`, paths.binary, port, name),
			active: serviceCommand{service, name, "status"}, stop: serviceCommand{service, name, "stop"},
			enable: serviceCommand{update, "add", name, "default"}, disable: serviceCommand{update, "del", name, "default"},
			start: serviceCommand{service, name, "start"},
		}, nil
	case "SysVinit":
		return sysvService(paths), nil
	default:
		return unixService{}, fmt.Errorf("unsupported service manager %q", platform)
	}
}

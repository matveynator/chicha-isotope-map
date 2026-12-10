//go:build !windows

package setupwizard

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func stopRegisteredService(service unixService) error {
	if len(service.active) == 0 {
		return service.stop.run()
	}
	output, err := service.active.output()
	if err == nil {
		return service.stop.run()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if service.active[0] == "/bin/launchctl" {
			if strings.Contains(output, "Could not find service") {
				return nil
			}
		} else if exit.ExitCode() == 1 || exit.ExitCode() == 3 {
			return nil
		}
	}
	return err
}

func launchdService(paths servicePaths) (unixService, error) {
	label := "net.zabiyaka." + serviceName(paths.port)
	file := "/Library/LaunchDaemons/" + label + ".plist"
	var binary strings.Builder
	if err := xml.EscapeText(&binary, []byte(paths.binary)); err != nil {
		return unixService{}, err
	}
	return unixService{
		file: file,
		definition: fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>--service-port</string><string>%d</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>Umask</key><integer>63</integer>
</dict>
</plist>
`, label, binary.String(), paths.port),
		active: serviceCommand{"/bin/launchctl", "print", "system/" + label},
		stop:   serviceCommand{"/bin/launchctl", "bootout", "system/" + label},
		enable: serviceCommand{"/bin/launchctl", "enable", "system/" + label},
		start:  serviceCommand{"/bin/launchctl", "bootstrap", "system", file},
	}, nil
}

func bsdService(platform string, paths servicePaths) unixService {
	name := strings.ReplaceAll(serviceName(paths.port), "-", "_")
	file := "/etc/rc.d/" + name
	if platform == "freebsd" {
		file = "/usr/local/etc/rc.d/" + name
	}
	return unixService{
		file:         file,
		settingsFile: "/etc/rc.conf.d/" + name, enableFlag: name + "_enable",
		definition: fmt.Sprintf(`#!/bin/sh
# PROVIDE: %[1]s
# REQUIRE: NETWORKING
# KEYWORD: shutdown

. /etc/rc.subr
name="%[1]s"
rcvar="%[1]s_enable"
command="%[2]s"
pidfile="/var/run/%[1]s.pid"
start_cmd=chicha_start

chicha_start() {
    "$command" --service-port %[3]d </dev/null >/dev/null 2>&1 &
    echo "$!" > "$pidfile"
}

load_rc_config "$name"
run_rc_command "$1"
`, name, paths.binary, paths.port),
		active: serviceCommand{file, "onestatus"}, stop: serviceCommand{file, "onestop"}, start: serviceCommand{file, "start"},
	}
}

func sysvService(paths servicePaths) unixService {
	name := serviceName(paths.port)
	file := "/etc/init.d/" + name
	update := systemCommand("update-rc.d")
	var enable, disable serviceCommand
	if update != "" {
		enable = serviceCommand{update, name, "defaults"}
		disable = serviceCommand{update, "-f", name, "remove"}
	} else {
		chkconfig := systemCommand("chkconfig")
		enable = serviceCommand{chkconfig, "--add", name}
		disable = serviceCommand{chkconfig, "--del", name}
	}
	return unixService{
		file: file,
		definition: fmt.Sprintf(`#!/bin/sh
# chkconfig: 2345 90 10
# description: Chicha Isotope Map
### BEGIN INIT INFO
# Provides:          %[1]s
# Required-Start:    $local_fs $network
# Required-Stop:     $local_fs $network
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: Chicha Isotope Map
### END INIT INFO

binary="%[2]s"
pidfile="/var/run/%[1]s.pid"

running() {
    [ -r "$pidfile" ] || return 1
    read -r pid < "$pidfile" || return 1
    case "$pid" in ''|*[!0-9]*) return 1 ;; esac
    [ "$pid" -gt 1 ] && [ "$(readlink "/proc/$pid/exe")" = "$binary" ]
}

case "$1" in
    start)
        running && exit 0
        "$binary" --service-port %[3]d </dev/null >/dev/null 2>&1 &
        echo "$!" > "$pidfile"
        ;;
    stop)
        if running; then
            kill "$pid" || exit 1
            remaining=60
            while running; do
                [ "$remaining" -gt 0 ] || exit 1
                sleep 1
                remaining=$((remaining - 1))
            done
        fi
        rm -f "$pidfile"
        ;;
    status) running || exit 3 ;;
    restart) "$0" stop && "$0" start ;;
    *) exit 2 ;;
esac
`, name, paths.binary, paths.port),
		active: serviceCommand{file, "status"}, stop: serviceCommand{file, "stop"}, start: serviceCommand{file, "start"},
		enable: enable, disable: disable,
	}
}

func RunService(_ int, run func(<-chan struct{}, func())) error {
	run(nil, nil)
	return nil
}

package setupwizard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func requireAdministrator() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this command as Administrator")
	}
	return nil
}

func serviceRoots() (string, string, string, error) {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", "", "", err
	}
	// LocalSystem needs a location ordinary users cannot replace with a junction.
	root := filepath.Join(programFiles, applicationName)
	return root, root, applicationName + ".exe", nil
}

func prepareServiceDirectories(paths servicePaths) error {
	if err := os.MkdirAll(paths.data, 0o700); err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(paths.data, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func detectServicePlatform() (string, error) {
	return "Windows Service Control Manager", nil
}

func configureService(_ string, paths servicePaths, installFiles func() error) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	name := serviceName(paths.port)
	service, err := manager.OpenService(name)
	exists := err == nil
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return err
	}
	if exists {
		defer service.Close()
		if err := stopWindowsService(service); err != nil {
			return err
		}
	}
	if err := installFiles(); err != nil {
		return err
	}
	args := []string{"--service-port", strconv.Itoa(paths.port)}
	if exists {
		settings, err := service.Config()
		if err != nil {
			return err
		}
		settings.StartType = mgr.StartAutomatic
		settings.BinaryPathName = windows.ComposeCommandLine(append([]string{paths.binary}, args...))
		if err := service.UpdateConfig(settings); err != nil {
			return err
		}
	} else {
		service, err = manager.CreateService(name, paths.binary, mgr.Config{
			DisplayName: "Chicha Isotope Map (" + strconv.Itoa(paths.port) + ")",
			StartType:   mgr.StartAutomatic,
		}, args...)
		if err != nil {
			return err
		}
		defer service.Close()
	}
	if err := service.Start(); err != nil {
		return err
	}
	return waitWindowsService(service, svc.Running)
}

func uninstallService(_ string, paths servicePaths) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(serviceName(paths.port))
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) || errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return nil
	}
	if err != nil {
		return err
	}
	defer service.Close()
	if err := stopWindowsService(service); err != nil {
		return err
	}
	return service.Delete()
}

func stopWindowsService(service *mgr.Service) error {
	status, err := service.Query()
	if err != nil || status.State == svc.Stopped {
		return err
	}
	if status.State != svc.StopPending {
		if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return err
		}
	}
	return waitWindowsService(service, svc.Stopped)
}

func waitWindowsService(service *mgr.Service, want svc.State) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		status, err := service.Query()
		if err != nil {
			return err
		}
		if status.State == want {
			return nil
		}
		if want == svc.Running && status.State == svc.Stopped {
			return fmt.Errorf("%s exited during startup (Windows error %d)", service.Name, status.Win32ExitCode)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for %s to reach service state %d", service.Name, want)
}

func RunService(port int, run func(<-chan struct{}, func())) error {
	return svc.Run(serviceName(port), windowsService{run: run})
}

type windowsService struct {
	run func(<-chan struct{}, func())
}

func (service windowsService) Execute(_ []string, requests <-chan svc.ChangeRequest, updates chan<- svc.Status) (bool, uint32) {
	stop := make(chan struct{})
	done := make(chan struct{})
	ready := make(chan struct{})
	status := svc.Status{State: svc.StartPending, WaitHint: 60000}
	updates <- status
	go func() {
		defer close(done)
		service.run(stop, func() { close(ready) })
	}()

	for {
		select {
		case <-ready:
			ready = nil
			status = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			updates <- status
		case request, ok := <-requests:
			if ok && request.Cmd != svc.Stop && request.Cmd != svc.Shutdown {
				if request.Cmd == svc.Interrogate {
					updates <- status
				}
				continue
			}
			close(stop)
			updates <- svc.Status{State: svc.StopPending, WaitHint: 60000}
			<-done
			return false, 0
		case <-done:
			return false, 0
		}
	}
}

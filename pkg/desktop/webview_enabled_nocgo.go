//go:build desktop && !cgo && !windows

package desktop

import "fmt"

// RunWebviewWindow returns a clear error when desktop builds are compiled
// without CGO. The Unix webview backends require CGO.
func RunWebviewWindow(address, appVersion string) error {
	_ = address
	_ = appVersion
	return fmt.Errorf("desktop mode requires CGO_ENABLED=1; rebuild with CGO and -tags desktop or run with -desktop=false")
}

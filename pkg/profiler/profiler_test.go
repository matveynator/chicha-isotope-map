package profiler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicHTTPAndHTTPS(t *testing.T) {
	s, err := New("test", "sqlite", nil)
	if err != nil { t.Fatal(err) }
	defer s.Close()
	request := func(method, base, path, origin string, header bool, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.10:12345"
		if origin != "" { r.Header.Set("Origin", origin) }
		if header { r.Header.Set("X-Pelora-Profiler", "1") }
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	for _, base := range []string{"http://example.com", "https://example.com"} {
		if w := request("GET", base, "/profiler/", "", false, ""); w.Code != http.StatusOK ||
			!strings.Contains(w.Body.String(), "Record profile") || w.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("public dashboard on %s: %d", base, w.Code)
		}
		if w := request("GET", base, "/profiler/state", "", false, ""); w.Code != http.StatusOK {
			t.Fatalf("public state on %s: %d", base, w.Code)
		}
		if w := request("GET", base, "/profiler/report", "", false, ""); w.Code != http.StatusNotFound {
			t.Fatalf("missing report on %s: %d", base, w.Code)
		}
		if w := request("GET", base, "/profiler/record", "", false, ""); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("record GET on %s: %d", base, w.Code)
		}
		if w := request("POST", base, "/profiler/record", "https://evil.example", true, "{\"Seconds\":30}"); w.Code != http.StatusForbidden {
			t.Fatalf("cross-host record on %s: %d", base, w.Code)
		}
		if w := request("POST", base, "/profiler/record", base, false, "{\"Seconds\":30}"); w.Code != http.StatusForbidden {
			t.Fatalf("missing custom header on %s: %d", base, w.Code)
		}
		// A rejected duration proves the request reached validation rather than authentication.
		if w := request("POST", base, "/profiler/record", base, true, "{\"Seconds\":1}"); w.Code != http.StatusBadRequest {
			t.Fatalf("record validation on %s: %d", base, w.Code)
		}
	}
	// A proxy can terminate HTTPS before forwarding the request over HTTP.
	if w := request("POST", "http://example.com", "/profiler/record", "https://example.com", true, "{\"Seconds\":1}"); w.Code != http.StatusBadRequest {
		t.Fatalf("proxied HTTPS validation: %d", w.Code)
	}
	if w := request("POST", "http://example.com", "/profiler/record", "http://example.com", true, "{\"Seconds\":30}"); w.Code != http.StatusOK {
		t.Fatalf("public HTTP recording: %d", w.Code)
	}
}
func TestProfileCaptureAndReport(t *testing.T){
	s,err:=New("test","sqlite",nil);if err!=nil{t.Fatal(err)};defer s.Close()
	st,err:=s.exchange(context.Background(),command{action:"record",seconds:1});if err!=nil||!st.Busy{t.Fatal(st,err)}
	st,err=s.exchange(context.Background(),command{action:"record",seconds:1});if err!=nil||st.Error==""{t.Fatal("overlapping capture accepted")}
	deadline:=time.Now().Add(10*time.Second)
	for time.Now().Before(deadline){
		st,err=s.exchange(context.Background(),command{action:"state"});if err!=nil{t.Fatal(err)}
		if st.Report!=nil{
			if st.Report.Error!=""{t.Fatal(st.Report.Error)}
			if len(st.Report.Files["cpu.pprof"])==0||!strings.Contains(st.Report.Text,"HTTP handler wall time"){t.Fatal("missing report")}
			return
		}
		time.Sleep(25*time.Millisecond)
	}
	t.Fatal("capture did not finish")
}
func TestRoutesDoNotLeakParameters(t *testing.T){
	if got:=routeName("/api/cesium-terrain/1/2/3");got!="/api/cesium-terrain/*"{t.Fatal(got)}
	if got:=routeName("/private-secret");got!="other"{t.Fatal(got)}
}
var _ http.Handler = (*Service)(nil)


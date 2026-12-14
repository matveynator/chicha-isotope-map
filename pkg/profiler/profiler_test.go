package profiler

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
func TestProfileCaptureAndReport(t *testing.T) {
	s,err:=New("test","sqlite",nil)
	if err!=nil{t.Fatal(err)}
	defer s.Close()
	ctx:=context.Background()
	start:=func(){
		st,err:=s.exchange(ctx,command{action:"record",seconds:1})
		if err!=nil||!st.Busy||st.Error!=""{t.Fatal(st,err)}
	}
	wait:=func()*record{
		deadline:=time.Now().Add(10*time.Second)
		for time.Now().Before(deadline){
			st,err:=s.exchange(ctx,command{action:"state"})
			if err!=nil{t.Fatal(err)}
			if st.Report!=nil{
				if st.Report.Error!=""{t.Fatal(st.Report.Error)}
				return st.Report
			}
			if !st.Busy&&st.Error!=""{t.Fatal(st.Error)}
			time.Sleep(25*time.Millisecond)
		}
		t.Fatal("capture did not finish")
		return nil
	}
	start()
	st,err:=s.exchange(ctx,command{action:"record",seconds:1})
	if err!=nil||st.Error==""{t.Fatal("overlapping capture accepted")}
	first:=wait()
	info,err:=os.Stat(filepath.Join(first.Directory,"cpu.pprof"))
	if err!=nil||info.Size()==0{t.Fatal("missing CPU profile",err)}
	text,err:=os.ReadFile(filepath.Join(first.Directory,"report.md"))
	if err!=nil||!strings.Contains(string(text),"HTTP handler wall time")||first.Text!=""{t.Fatal("missing disk report",err)}
	z,err:=zip.OpenReader(filepath.Join(first.Directory,"pelora-profile.zip"))
	if err!=nil{t.Fatal(err)}
	names:=make(map[string]bool)
	for _,file:=range z.File{names[file.Name]=true}
	if err:=z.Close();err!=nil{t.Fatal(err)}
	if !names["report.md"]||!names["cpu.pprof"]||!names["summary.md"]||!names["requests.json"]||!names["system.json"]{t.Fatal("missing archive files")}
	for _,path:=range []string{"/profiler/report","/profiler/summary","/profiler/requests","/profiler/archive"}{
		w:=httptest.NewRecorder()
		s.ServeHTTP(w,httptest.NewRequest("GET","http://example.com"+path,nil))
		if w.Code!=http.StatusOK||w.Body.Len()==0{t.Fatal("missing download",path,w.Code)}
	}
	start()
	if _,err:=os.Stat(first.Directory);!os.IsNotExist(err){t.Fatal("previous capture remains",err)}
	w:=httptest.NewRecorder()
	s.ServeHTTP(w,httptest.NewRequest("GET","http://example.com/profiler/report",nil))
	if w.Code!=http.StatusNotFound{t.Fatal("old report still available",w.Code)}
	second:=wait()
	if first.Directory==second.Directory{t.Fatal("capture path was reused")}
	entries,err:=os.ReadDir(s.directory)
	if err!=nil||len(entries)!=1{t.Fatal("expected exactly one capture",entries,err)}
	s.Close()
	if _,err:=os.Stat(s.directory);!os.IsNotExist(err){t.Fatal("temporary directory remains after shutdown",err)}
}
func TestRoutesDoNotLeakParameters(t *testing.T){
	if got:=routeName("/api/cesium-terrain/1/2/3");got!="/api/cesium-terrain/*"{t.Fatal(got)}
	if got:=routeName("/private-secret");got!="other"{t.Fatal(got)}
}
var _ http.Handler = (*Service)(nil)


func TestObservedHTTPAndCounters(t *testing.T) {
	s,err:=New("test","sqlite",nil)
	if err!=nil{t.Fatal(err)}
	defer s.Close()
	handler:=s.Observe(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		Count(r.Context(),"dem/tile-hit",1)
		Count(r.Context(),"dem/tile-miss",3)
		w.Header().Set("Content-Encoding","identity")
		if _,err:=w.Write([]byte("abcd"));err!=nil{t.Error(err)}
		if err:=http.NewResponseController(w).Flush();err!=nil{t.Error(err)}
	}))
	w:=httptest.NewRecorder()
	handler.ServeHTTP(w,httptest.NewRequest("GET","http://example.com/static/Cesium.js?secret=hidden",nil))
	if w.Code!=http.StatusOK||w.Body.String()!="abcd"||w.Header().Get("Server-Timing")==""{t.Fatal(w.Code,w.Body.String())}
	routes:=make(map[string]*routeStats)
	var samples []requestSample
	var omitted uint64
	// Test the deterministic formatting and request accounting independently
	// of the owner goroutine consuming the live observation queue.
	addObservation(routes,&samples,&omitted,observation{route:"counter:dem/tile-hit",value:1})
	addObservation(routes,&samples,&omitted,observation{route:"counter:dem/tile-miss",value:3})
	addObservation(routes,&samples,&omitted,observation{route:"/static/*",value:4,elapsed:time.Millisecond,request:&requestSample{Asset:"Cesium.js",Bytes:4,Status:200}})
	report:=formatDiagnostics(routes,samples,omitted)
	if !strings.Contains(report,"25.0% hits")||!strings.Contains(report,"Cesium.js")||!strings.Contains(report,"4 bytes"){t.Fatal(report)}
	if safeAsset("/s/private-id")!=""||safeAsset("/static/a|b")!=""||validRequestID("bad\nheader"){t.Fatal("unsafe labels")}
	if !strings.Contains(aiSummary("# Pelora performance report\nVersion: test\n",routes,samples,0),"Inclusive CPU costs overlap"){t.Fatal("missing AI interpretation")}
}
func TestObservationWindow(t *testing.T){
	start:=time.Now();end:=start.Add(time.Second)
	if !inObservationWindow(observation{start:start,elapsed:time.Second},start,end){t.Fatal("valid event excluded")}
	if inObservationWindow(observation{start:start,elapsed:2*time.Second},start,end){t.Fatal("late event included")}
}

func TestPDFScriptEndpoint(t *testing.T) {
	s,err:=New("test","sqlite",nil)
	if err!=nil{t.Fatal(err)}
	defer s.Close()
	w:=httptest.NewRecorder()
	s.ServeHTTP(w,httptest.NewRequest("GET","http://example.com/profiler/report_pdf.js",nil))
	if w.Code!=http.StatusOK||!strings.Contains(w.Header().Get("Content-Type"),"javascript")||!strings.Contains(w.Body.String(),"buildPeloraReportPDF"){
		t.Fatal("PDF renderer unavailable",w.Code)
	}
	w=httptest.NewRecorder()
	s.ServeHTTP(w,httptest.NewRequest("GET","http://example.com/profiler/",nil))
	if !strings.Contains(w.Body.String(),"Download PDF report")||!strings.Contains(w.Header().Get("Content-Security-Policy"),"script-src 'self'"){
		t.Fatal("PDF export not wired into dashboard")
	}
}

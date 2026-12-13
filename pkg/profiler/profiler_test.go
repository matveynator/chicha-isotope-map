package profiler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuthenticationAndOrigin(t *testing.T){
	t.Setenv("PELORA_PROFILER_PASSWORD","test-secret")
	s,err:=New("test","sqlite",nil);if err!=nil{t.Fatal(err)};defer s.Close()
	request:=func(method,path string,auth bool,origin string)*httptest.ResponseRecorder{
		r:=httptest.NewRequest(method,"https://example.com"+path,strings.NewReader("{\"Seconds\":30}"))
		if auth{r.SetBasicAuth("profiler","test-secret")}
		if origin!=""{r.Header.Set("Origin",origin);r.Header.Set("X-Pelora-Profiler","1")}
		w:=httptest.NewRecorder();s.ServeHTTP(w,r);return w
	}
	if w:=request("GET","/profiler/",false,"");w.Code!=401{t.Fatal(w.Code)}
	bad := httptest.NewRequest("GET", "https://example.com/profiler/", nil)
	bad.SetBasicAuth("profiler", "incorrect")
	wrong := httptest.NewRecorder()
	s.ServeHTTP(wrong, bad)
	if wrong.Code != http.StatusUnauthorized {
		t.Fatal("incorrect password accepted", wrong.Code)
	}
	for i := 0; i < cap(s.authSlots); i++ { s.authSlots <- struct{}{} }
	if w := request("GET", "/profiler/", true, ""); w.Code != http.StatusTooManyRequests {
		t.Fatal("unbounded authentication work", w.Code)
	}
	for i := 0; i < cap(s.authSlots); i++ { <-s.authSlots }
	if w:=request("GET","/profiler/",true,"");w.Code!=200||!strings.Contains(w.Body.String(),"Record profile"){t.Fatal(w.Code)}
	if w:=request("POST","/profiler/record",true,"https://evil.example");w.Code!=403{t.Fatal(w.Code)}
	if w:=request("GET","/profiler/record",true,"");w.Code!=405{t.Fatal(w.Code)}
	if w:=request("GET","/profiler/report",true,"");w.Code!=404{t.Fatal(w.Code)}
}
func TestProfileCaptureAndReport(t *testing.T){
	t.Setenv("PELORA_PROFILER_PASSWORD","test-secret")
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

func TestRejectOverlongPassword(t *testing.T) {
	t.Setenv("PELORA_PROFILER_PASSWORD", strings.Repeat("x", 73))
	s, err := New("test", "sqlite", nil)
	if err == nil {
		s.Close()
		t.Fatal("accepted password beyond bcrypt's 72-byte limit")
	}
}

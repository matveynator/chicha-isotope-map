// Package profiler provides an opt-in, bounded diagnostic session for Pelora.
package profiler

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"runtime/trace"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "embed"

	"github.com/google/pprof/profile"
)

//go:embed dashboard.html
var dashboard []byte

//go:embed report_pdf.js
var reportPDFScript []byte

//go:embed capture_clock.js
var captureClockScript []byte

// BuildRevision is injected by release builds that disable automatic VCS metadata.
var BuildRevision string

// SourceRevision prefers the release stamp for builds made from an archive.
func SourceRevision() (revision, modified string) {
	revision = BuildRevision
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if revision == "" { revision = setting.Value }
			case "vcs.modified":
				modified = setting.Value
			}
		}
	}
	if revision == "" { revision = "unknown (build metadata unavailable)" }
	return revision, modified
}

const profileLimit = 8 << 20

type Service struct {
	directory string
	version, driver, model string
	db *sql.DB
	commands chan command
	timings chan observation
	stop, done chan struct{}
}

type command struct {
	action string
	seconds int
	trace bool
	reply chan state
}
type state struct {
	Started time.Time
	Seconds int
	Busy bool
	Error string
	Report *record
}
type record struct {
	Started, Finished time.Time
	Directory string
	Text string // Transient until the report is written to disk.
	Summary string
	Requests []requestSample
	Error string
}
type observation struct {
	route string
	start time.Time
	elapsed time.Duration
	value uint64
	request *requestSample
	marker markerTraceScope
}
type routeStats struct {
	count uint64
	cancelled, failed uint64
	value, maximumValue uint64
	total, maximum time.Duration
	bins [13]uint64
}
var latencyBounds = [...]time.Duration{
	time.Millisecond, 5*time.Millisecond, 10*time.Millisecond, 25*time.Millisecond,
	50*time.Millisecond, 100*time.Millisecond, 250*time.Millisecond, 500*time.Millisecond,
	time.Second, 2*time.Second, 5*time.Second, 15*time.Second,
}

// New starts the diagnostic owner. The caller must explicitly enable the public
// profiler; there is no password or transport restriction on its endpoints.
func New(version, driver string, db *sql.DB, model ...string) (*Service, error) {
	return NewInDirectory(version, driver, db, "", model...)
}

func NewInDirectory(version, driver string, db *sql.DB, dataPath string, model ...string) (*Service, error) {
	// Use a private, process-specific directory to avoid symlink races or deleting
	// another Pelora instance's recordings. Windows has no standard /tmp.
	parent := "/tmp"
	if runtime.GOOS == "windows" { parent = os.TempDir() }
	if dataPath != "" {
		parent = filepath.Join(dataPath, "profiles")
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, err
		}
	}
	directory, err := os.MkdirTemp(parent, "pelora-profiler-")
	if err != nil { return nil, fmt.Errorf("profiler temporary directory: %w", err) }
	log.Printf("WARNING: Profiler enabled at /profiler/ (public access, no authentication); recordings: %s. Disable --profiler after testing.", directory)
	s := &Service{directory:directory, version:version, driver:driver, db:db,
		commands:make(chan command), timings:make(chan observation, 2048), stop:make(chan struct{}), done:make(chan struct{})}
	if len(model)>0{s.model=model[0]}
	go s.run()
	return s,nil
}

func (s *Service) Close() {
	select { case <-s.done: return; case s.commands <- command{action:"close"}: }
	<-s.done
}

// Only the session owner mutates state. Capture workers publish immutable results.
func (s *Service) run() {
	defer close(s.done)
	defer func(){if err:=os.RemoveAll(s.directory);err!=nil{log.Printf("profiler cleanup: %v",err)}}()
	var current state
	var activeDirectory string
	var routes map[string]*routeStats
	var requests []requestSample
	var omitted uint64
	var markerTraces map[markerTraceScope]map[string]*routeStats
	var markerTraceOmitted uint64
	finished := make(chan *record, 1)
	for {
		select {
		case c := <-s.commands:
			switch c.action {
			case "close":
				close(s.stop)
				if current.Busy { <-finished }
				return
			case "record":
				if current.Busy {
					c.reply <- state{Busy:true, Error:"A recording is already running"}
					continue
				}
				// Invalidate and remove the previous test before starting another.
				// Each test has a unique path so concurrent HTTP readers can never
				// accidentally read a replacement recording.
				current = state{}
				if activeDirectory != "" {
					if err := os.RemoveAll(activeDirectory); err != nil {
						current.Error = "Cannot remove previous profiler test"
						log.Printf("profiler cleanup: %v",err)
						c.reply <- current
						continue
					}
					activeDirectory = ""
				}
				directory,err:=os.MkdirTemp(s.directory,"test-")
				if err!=nil{
					current.Error="Cannot create profiler test directory"
					log.Printf("profiler storage: %v",err)
					c.reply<-current
					continue
				}
				activeDirectory=directory
				current = state{Busy:true, Started:time.Now(), Seconds:c.seconds}
				routes = make(map[string]*routeStats)
				requests=nil; omitted=0
				markerTraces = make(map[markerTraceScope]map[string]*routeStats)
				markerTraceOmitted = 0
				go func(started time.Time, seconds int, tracing bool, directory string) {
					finished <- s.capture(started, time.Duration(seconds)*time.Second, tracing,directory)
				}(current.Started,c.seconds,c.trace,directory)
			}
			c.reply <- current
		case event := <-s.timings:
			if !current.Busy || !inObservationWindow(event,current.Started,current.Started.Add(time.Duration(current.Seconds)*time.Second)) { continue }
			addObservation(routes,&requests,&omitted,event)
			collectMarkerTrace(markerTraces, &markerTraceOmitted, event)

		case result := <-finished:
			// Include observations already queued before the recording completed.
			for n:=len(s.timings); n>0; n-- {
				event:=<-s.timings
				if !inObservationWindow(event,current.Started,current.Started.Add(time.Duration(current.Seconds)*time.Second)) { continue }
				addObservation(routes,&requests,&omitted,event)
			collectMarkerTrace(markerTraces, &markerTraceOmitted, event)
			}
			result.Requests=requests
			result.Text += fmt.Sprintf("\nHTTP/counter observation window: %s to %s (requested interval; profile setup/teardown may differ).\n",current.Started.UTC().Format(time.RFC3339Nano),current.Started.Add(time.Duration(current.Seconds)*time.Second).UTC().Format(time.RFC3339Nano))+formatRoutes(routes)+formatDiagnostics(routes,requests,omitted)+aiGuide
			markerReport := formatMarkerTraces(markerTraces, markerTraceOmitted)
			result.Summary=aiSummary(result.Text,routes,requests,omitted) + formatMarkerTracesCompact(markerReport)
			result.Text += markerReport
			markerTraces = nil
			current.Busy=false
			current.Error=result.Error
			if err:=persistRecord(result);err!=nil{
				current.Error="Cannot save profiler report"
				log.Printf("profiler storage: %v",err)
				if cleanupErr:=os.RemoveAll(activeDirectory);cleanupErr!=nil{log.Printf("profiler cleanup: %v",cleanupErr)}else{activeDirectory=""}
			}else{
				// Only metadata remains in memory after the capture.
				result.Text=""; result.Summary=""; result.Requests=nil
				current.Report=result
			}
			routes=nil
		}
	}
}

func (s *Service) exchange(ctx context.Context, c command) (state,error) {
	c.reply=make(chan state,1)
	select {case s.commands<-c:case <-ctx.Done():return state{},ctx.Err();case <-s.done:return state{},errors.New("profiler stopped")}
	select {case result:=<-c.reply:return result,nil;case <-ctx.Done():return state{},ctx.Err();case <-s.done:return state{},errors.New("profiler stopped")}
}

// Preserve ResponseWriter capabilities (SSE flushing, websocket hijacking and streaming).
// No URLs, query parameters or client identifiers are retained.
func (s *Service) Observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		route:=routeName(r.URL.Path)
		if route=="profiler" {next.ServeHTTP(w,r);return}
		start:=time.Now()
		ctx:=context.WithValue(r.Context(), serviceKey{},s)
		// WebSocket and other handlers retain their original writer interfaces.
		var measured *measuredWriter
		id:=""
		if traceableRoute(route) {
			id=rand.Text()
			if route=="/stream_markers"||route=="/stream_filtered_markers"{if candidate:=r.URL.Query().Get("pelora_profile_id");validRequestID(candidate){id=candidate}}
			if route == "/api/marker-regions/stream" {
				if candidate := r.Header.Get("X-Pelora-Profile-ID"); validRequestID(candidate) {
					id = candidate
				}
			}
			if route == "/api/marker-regions/stream" {
				ctx = context.WithValue(ctx, markerTraceKey{}, markerTraceScope{requestID: id, region: -1})
			}
			w.Header().Add("Server-Timing","pelora;desc=\""+id+"\"")
			w.Header().Set("X-Pelora-Request-ID",id)
			measured=&measuredWriter{ResponseWriter:w,start:start}
			w=measured
		}
		defer func(){
			event:=observation{route:route,start:start,elapsed:time.Since(start),marker:markerScope(ctx)}
			if measured!=nil{
				event.value=measured.bytes
				event.request=&requestSample{ID:id,Route:route,Asset:safeAsset(r.URL.Path),Protocol:r.Proto,
					Start:start.UTC(),DurationMS:ms(event.elapsed),FirstWriteMS:ms(measured.first),WriteMS:ms(measured.write),
					Bytes:measured.bytes,Status:measured.status,Encoding:w.Header().Get("Content-Encoding"),
					Cancelled:r.Context().Err()!=nil,WriteFailed:measured.failed}
			}
			select {case s.timings<-event:default:}
		}()
		pprof.Do(ctx,pprof.Labels("route",route),func(ctx context.Context){next.ServeHTTP(w,r.WithContext(ctx))})
	})
}
type serviceKey struct{}

// Enabled and Stage keep the diagnostic dependency request-scoped, without global state.
func Enabled(ctx context.Context) bool {
	if ctx==nil{return false}
	_,ok:=ctx.Value(serviceKey{}).(*Service)
	return ok
}
func Stage(ctx context.Context, name string, start time.Time, elapsed time.Duration) {
	if ctx == nil {
		return
	}
	s, ok := ctx.Value(serviceKey{}).(*Service)
	if !ok || elapsed <= 0 {
		return
	}
	switch name {
	case "markers/first-send", "markers/sql-query", "markers/sql-first-row", "markers/sql-first-page", "markers/sql-next-page", "markers/sql-summary-page", "markers/cards",
		"filtered/first-send", "filtered/sql-query", "filtered/sql-first-row", "filtered/sql-first-page", "filtered/cards",
		"markers/sql-initial-page", "markers/sql-summary-query", "markers/sql-summary-scan",
		"markers/cards-page", "markers/summary-compute", "markers/cell-compute", "markers/region-wall",
		"markers/revision-query", "markers/dispatch-queue", "markers/event-channel", "markers/row-channel", "markers/summary-channel", "markers/prepared-queue", "markers/prepared-build",
		"sse/write-frame", "sse/gzip-finish", "sse/transport-write",
		"dem/queue", "dem/render", "dem/raster-load", "database/queue", "sse/serialize", "sse/flush", "sse/gzip-flush", "sse/transport-flush", "api/cache-load":
	default:
		return
	}
	select {
	case s.timings <- observation{route: "stage:" + name, start: start, elapsed: elapsed, marker: markerScope(ctx)}:
	default:
	}
}
func routeName(path string)string{
	switch path {
	case "/", "/stream_markers", "/stream_filtered_markers", "/api/marker-regions/stream", "/api/marker-revision", "/ws/environment", "/get_markers", "/stream_playback", "/realtime_history", "/upload":return path
	}
	for _,prefix:=range []string{"/api/cesium-terrain/","/static/","/trackid/","/s/","/api/","/desktop/","/profiler/"}{
		if strings.HasPrefix(path,prefix){if prefix=="/profiler/"{return "profiler"};return prefix+"*"}
	}
	return "other"
}
func formatRoutes(routes map[string]*routeStats)string{
	names:=make([]string,0,len(routes))
	for n:=range routes{if !strings.HasPrefix(n,"counter:"){names=append(names,n)}}
	sort.Slice(names,func(i,j int)bool{return routes[names[i]].total>routes[names[j]].total})
	var b strings.Builder
	b.WriteString("\n## HTTP handler wall time (completed requests, bounded best-effort samples) and marker stages\nIncludes network/DB waits; long-lived streams still active at the end are excluded. Percentiles are histogram upper bounds.\n\n| Route | Calls | Total ms | Mean ms | Max ms | p50 | p95 | p99 |\n|---|---:|---:|---:|---:|---|---|---|\n")
	for _,n:=range names{
		st:=routes[n]
		fmt.Fprintf(&b,"| %s | %d | %.2f | %.2f | %.2f | %s | %s | %s |\n",n,st.count,ms(st.total),ms(st.total)/float64(st.count),ms(st.maximum),percentile(st,50),percentile(st,95),percentile(st,99))
	}
	return b.String()
}
func ms(d time.Duration)float64{return float64(d)/float64(time.Millisecond)}
func percentile(st *routeStats,p uint64)string{
	var seen uint64
	for i,n:=range st.bins{seen+=n;if seen>=(st.count*p+99)/100{if i==len(latencyBounds){return ">15s"};return latencyBounds[i].String()}}
	return "-"
}

func (s *Service) ServeHTTP(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","no-store")
	w.Header().Set("X-Content-Type-Options","nosniff")
	w.Header().Set("X-Frame-Options","DENY")
	w.Header().Set("Referrer-Policy","no-referrer")
	switch r.URL.Path {
	case "/profiler/":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy","default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		_,_=w.Write(dashboard)
	case "/profiler/capture_clock.js":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		w.Header().Set("Content-Type","application/javascript; charset=utf-8")
		_,_=w.Write(captureClockScript)
	case "/profiler/report_pdf.js":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		w.Header().Set("Content-Type","application/javascript; charset=utf-8")
		_,_=w.Write(reportPDFScript)
	case "/profiler/record":
		if r.Method!=http.MethodPost{http.Error(w,"Method not allowed",405);return}
		origin,err:=url.Parse(r.Header.Get("Origin"))
		// Accept HTTP and HTTPS, including TLS termination at a reverse proxy.
		// Keep the host and custom-header check to prevent cross-site browser POSTs.
		if err!=nil || !strings.EqualFold(origin.Host,r.Host) || r.Header.Get("X-Pelora-Profiler")!="1" || (origin.Scheme!="http" && origin.Scheme!="https"){
			http.Error(w,"Invalid origin",403);return
		}
		var req struct{Seconds int; Trace bool}
		if err:=json.NewDecoder(http.MaxBytesReader(w,r.Body,1024)).Decode(&req);err!=nil{http.Error(w,"Invalid request",400);return}
		switch req.Seconds{case 30,60,180,300:default:http.Error(w,"Invalid duration",400);return}
		s.respond(w,r,command{action:"record",seconds:req.Seconds,trace:req.Trace})
	case "/profiler/state":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		s.respond(w,r,command{action:"state"})
	case "/profiler/report","/profiler/summary","/profiler/requests","/profiler/flame","/profiler/archive":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		st,err:=s.exchange(r.Context(),command{action:"state"})
		if err!=nil || st.Report==nil{http.Error(w,"No completed report",404);return}
		root,err:=os.OpenRoot(st.Report.Directory)
		if err!=nil{http.Error(w,"Report no longer available",404);return}
		defer root.Close()
		name:="report.md"
		contentType:="text/plain; charset=utf-8"
		if r.URL.Path=="/profiler/archive"{name="pelora-profile.zip";contentType="application/zip"}
		if r.URL.Path=="/profiler/summary"{name="summary.md"}
		if r.URL.Path=="/profiler/requests"{name="requests.json";contentType="application/json"}
		if r.URL.Path=="/profiler/flame"{name="flame.json";contentType="application/json"}
		file,err:=root.Open(name)
		if err!=nil{http.Error(w,"Report no longer available",404);return}
		defer file.Close()
		w.Header().Set("Content-Type",contentType)
		if name=="pelora-profile.zip"{w.Header().Set("Content-Disposition","attachment; filename=pelora-profile.zip")}
		http.ServeContent(w,r,name,time.Time{},file)
	default:http.NotFound(w,r)
	}
}
func (s *Service) respond(w http.ResponseWriter,r *http.Request,c command){
	st,err:=s.exchange(r.Context(),c)
	if err!=nil{http.Error(w,"Profiler unavailable",503);return}
	w.Header().Set("Content-Type","application/json")
	if c.action=="record" && st.Error!=""{w.WriteHeader(http.StatusConflict)}
	var finished time.Time;if st.Report!=nil{finished=st.Report.Finished}
	_ = json.NewEncoder(w).Encode(struct{Busy,Ready bool;Started,Finished,ServerNow time.Time;Seconds int;Error string}{st.Busy,st.Report!=nil,st.Started,finished,time.Now(),st.Seconds,st.Error})
}

// persistRecord builds the downloadable archive on disk before publishing the
// recording. Opening the finished archive avoids mixing two tests during downloads.
func persistRecord(r *record) error {
	root,err:=os.OpenRoot(r.Directory)
	if err!=nil{return err}
	defer root.Close()
	if err:=root.WriteFile("report.md",[]byte(r.Text),0600);err!=nil{return err}
	if err:=root.WriteFile("summary.md",[]byte(r.Summary),0600);err!=nil{return err}
	data,err:=json.Marshal(r.Requests);if err!=nil{return err}
	if err:=root.WriteFile("requests.json",data,0600);err!=nil{return err}
	file,err:=root.OpenFile("pelora-profile.zip",os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil{return err}
	z:=zip.NewWriter(file)
	for _,name:=range []string{"report.md","summary.md","requests.json","system.json","flame.json","cpu.pprof","heap.pprof","allocs.pprof","goroutine.pprof","block.pprof","mutex.pprof","threadcreate.pprof","runtime.trace"}{
		source,err:=root.Open(name)
		if errors.Is(err,os.ErrNotExist)&&name!="report.md"{continue}
		if err!=nil{_ = z.Close();_ = file.Close();return err}
		entry,err:=z.Create(name)
		if err==nil{_,err=io.Copy(entry,source)}
		err=errors.Join(err,source.Close())
		if err!=nil{_ = z.Close();_ = file.Close();return err}
	}
	return errors.Join(z.Close(),file.Close())
}

// CPU and trace streams are written directly to disk, with the same per-profile
// bound as the transient buffers used for Go snapshot parsing.
type limitedFile struct{
	file *os.File
	size int
	err error
}
func createLimitedFile(root *os.Root,name string)(*limitedFile,error){
	f,err:=root.OpenFile(name,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil{return nil,err}
	return &limitedFile{file:f},nil
}
func(f *limitedFile)Write(p []byte)(int,error){
	if f.err!=nil{return 0,f.err}
	if len(p)>profileLimit-f.size{f.err=errors.New("profile size limit exceeded");return 0,f.err}
	n,err:=f.file.Write(p);f.size+=n
	if err!=nil{f.err=err}
	return n,err
}
func(f *limitedFile)finish(root *os.Root,name string)error{
	err:=errors.Join(f.err,f.file.Close())
	if err==nil&&f.size==0{err=errors.New("empty profile")}
	if err!=nil{err=errors.Join(err,root.Remove(name))}
	return err
}

// Retain complete profiles only; a full buffer cannot grow without bound.
type limitedBuffer struct{bytes.Buffer; exceeded bool}
func(b *limitedBuffer)Write(p []byte)(int,error){
	if len(p)>profileLimit-b.Len(){b.exceeded=true;return 0,errors.New("profile size limit exceeded")}
	return b.Buffer.Write(p)
}
func snapshot(name string)([]byte,error){
	p:=pprof.Lookup(name)
	if p==nil{return nil,errors.New("profile not supported")}
	var b limitedBuffer
	err:=p.WriteTo(&b,0)
	if b.exceeded{return nil,errors.New("profile size limit exceeded")}
	return b.Bytes(),err
}
func deltaProfile(before,after []byte)([]byte,error){
	a,err:=profile.ParseData(after);if err!=nil{return nil,err}
	b,err:=profile.ParseData(before);if err!=nil{return nil,err}
	b.Scale(-1)
	combined,err:=profile.Merge([]*profile.Profile{a,b});if err!=nil{return nil,err}
	var out limitedBuffer
	err=combined.Write(&out)
	if out.exceeded{return nil,errors.New("profile delta size limit exceeded")}
	return out.Bytes(),err
}
func (s *Service) runtimeSnapshot()string{
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	db:="unavailable"
	if s.db!=nil{v:=s.db.Stats();db=fmt.Sprintf("open=%d in_use=%d idle=%d wait_count=%d cumulative_wait_ms=%.2f",v.OpenConnections,v.InUse,v.Idle,v.WaitCount,ms(v.WaitDuration))}
	return fmt.Sprintf("goroutines=%d heap_bytes=%d total_alloc_bytes=%d gc_count=%d gc_pause_total_ms=%.2f db_pool: %s",runtime.NumGoroutine(),m.HeapAlloc,m.TotalAlloc,m.NumGC,float64(m.PauseTotalNs)/float64(time.Millisecond),db)
}
// Scheduler histogram deltas describe runnable goroutine delay during this capture.
func schedulerCounts() ([]uint64,[]float64) {
	s:=[]metrics.Sample{{Name:"/sched/latencies:seconds"}}
	metrics.Read(s)
	if s[0].Value.Kind()!=metrics.KindFloat64Histogram{return nil,nil}
	h:=s[0].Value.Float64Histogram()
	return append([]uint64(nil),h.Counts...),append([]float64(nil),h.Buckets...)
}
func schedulerSummary(before []uint64)string{
	after,buckets:=schedulerCounts()
	if len(before)!=len(after)||len(buckets)!=len(after)+1{return "Scheduler histogram unavailable\n"}
	var total uint64
	for i,n:=range after{if n>=before[i]{after[i]=n-before[i]}else{after[i]=0};total+=after[i]}
	var b strings.Builder
	fmt.Fprintf(&b,"Scheduler runnable latency: %d samples",total)
	if total>0{
		for _,p:=range []uint64{50,95,99}{
			var seen uint64
			for i,n:=range after{seen+=n;if seen>=(total*p+99)/100{fmt.Fprintf(&b," p%d<=%.3f ms",p,buckets[i+1]*1000);break}}
		}
	}
	return b.String()+"\n"
}
func (s *Service) capture(start time.Time,duration time.Duration,tracing bool,directory string)*record{
	r:=&record{Started:start,Directory:directory}
	var b strings.Builder
	fmt.Fprintf(&b,"# Pelora performance report\n\nReport schema: 2\nVersion: %s\nGo: %s\nPlatform: %s/%s\nDatabase: %s\nCPU count: %d\nGOMAXPROCS: %d\nStarted: %s\nRequested seconds: %.0f\n",s.version,runtime.Version(),runtime.GOOS,runtime.GOARCH,s.driver,runtime.NumCPU(),runtime.GOMAXPROCS(0),start.UTC().Format(time.RFC3339),duration.Seconds())
	buildRevision, modified := SourceRevision()
	if modified != "" { fmt.Fprintf(&b,"vcs.modified: %s\n",modified) }
	fmt.Fprintf(&b,"Git revision: %s\nDEM model: %s\n",buildRevision,s.model)
	fmt.Fprintf(&b,"\n## Runtime snapshots (DB wait and GC counters are cumulative)\nBefore: %s\n",s.runtimeSnapshot())
	postgresBefore := s.postgresSnapshot()
	before:=make(map[string][]byte)
	for _,name:=range []string{"allocs","block","mutex"}{if data,err:=snapshot(name);err==nil{before[name]=data}}
	schedulerBefore,_:=schedulerCounts()
	root,err:=os.OpenRoot(directory)
	if err!=nil{r.Error=err.Error();r.Text=b.String()+"\nProfiler storage failed: "+r.Error;r.Finished=time.Now();return r}
	defer root.Close()
	cpu,err:=createLimitedFile(root,"cpu.pprof")
	if err!=nil{r.Error=err.Error();r.Text=b.String()+"\nCPU profile file failed: "+r.Error;r.Finished=time.Now();return r}
	if err:=pprof.StartCPUProfile(cpu);err!=nil{
		_ = cpu.file.Close();_ = root.Remove("cpu.pprof")
		r.Error=err.Error();r.Text=b.String()+"\nCPU profile failed: "+r.Error;r.Finished=time.Now();return r
	}
	// Pelora has no other block profiler; restore the normal disabled rate.
	runtime.SetBlockProfileRate(1000000)
	oldMutex:=runtime.SetMutexProfileFraction(10)
	var traceTimer *time.Timer
	var traceEnd <-chan time.Time
	traceActive:=false
	var traceFile *limitedFile
	if tracing {
		traceFile,err=createLimitedFile(root,"runtime.trace")
		if err==nil{
			if err=trace.Start(traceFile);err==nil{
				traceActive=true;traceTimer=time.NewTimer(5*time.Second);traceEnd=traceTimer.C
			}else{
				_ = traceFile.file.Close();_ = root.Remove("runtime.trace");traceFile=nil
			}
		}
		if err!=nil{fmt.Fprintf(&b,"Trace unavailable: %v\n",err)}
	}
	timer:=time.NewTimer(duration)
	ticker:=time.NewTicker(5*time.Second)
	systemTicker:=time.NewTicker(time.Second)
	system:=[]systemSample{sampleSystem(start)}
	defer timer.Stop();defer ticker.Stop();defer systemTicker.Stop()
	if traceTimer!=nil{defer traceTimer.Stop()}
recording:
	for{
		select{
		case <-s.stop:break recording
		case <-timer.C:break recording
		case <-traceEnd:trace.Stop();traceActive=false;traceEnd=nil
		case <-ticker.C:fmt.Fprintf(&b,"+%.1fs: %s\n",time.Since(start).Seconds(),s.runtimeSnapshot())
		case <-systemTicker.C:if len(system)<302{system=append(system,sampleSystem(start))}
		}
	}
	if traceActive{trace.Stop()}
	pprof.StopCPUProfile()
	runtime.SetBlockProfileRate(0)
	runtime.SetMutexProfileFraction(oldMutex)
	r.Finished=time.Now()
	fmt.Fprintf(&b,"After: %s\nActual seconds: %.2f\n",s.runtimeSnapshot(),r.Finished.Sub(start).Seconds())
	b.WriteString(formatPostgresDelta(postgresBefore,s.postgresSnapshot()))
	b.WriteString(schedulerSummary(schedulerBefore))
	system=append(system,sampleSystem(start))
	b.WriteString(systemSummary(system))
	if data,err:=json.Marshal(system);err==nil{if err=root.WriteFile("system.json",data,0600);err!=nil{fmt.Fprintf(&b,"System sample storage failed: %v\n",err)}}
	if err:=cpu.finish(root,"cpu.pprof");err!=nil{fmt.Fprintf(&b,"CPU profile omitted: %v\n",err)}
	if traceFile!=nil{if err:=traceFile.finish(root,"runtime.trace");err!=nil{fmt.Fprintf(&b,"Trace omitted: %v\n",err)}}
	if data,err:=root.ReadFile("cpu.pprof");err==nil{
		b.WriteString(analyze("cpu",data))
		b.WriteString(cpuUtilization(data,r.Finished.Sub(start)))
		if graph,err:=flameData(data);err==nil{if err=root.WriteFile("flame.json",graph,0600);err!=nil{fmt.Fprintf(&b,"Flame graph storage failed: %v\n",err)}}
	}
	for _,name:=range []string{"heap","allocs","goroutine","block","mutex","threadcreate"}{
		data,err:=snapshot(name)
		if err!=nil{fmt.Fprintf(&b,"%s: %v\n",name,err);continue}
		if initial:=before[name];initial!=nil{
			diff,err:=deltaProfile(initial,data)
			if err!=nil{fmt.Fprintf(&b,"%s delta unavailable: %v; cumulative snapshot follows\n",name,err)}else{data=diff}
		}
		if err:=root.WriteFile(name+".pprof",data,0600);err!=nil{
			_ = root.Remove(name+".pprof")
			fmt.Fprintf(&b,"%s storage: %v\n",name,err);continue
		}
		b.WriteString(analyze(name,data))
	}
	b.WriteString("\nInterpretation: sampled inclusive CPU/blocked time is not wall-clock latency or exact call count. Concurrent waits can exceed elapsed time. Heap and goroutines are end snapshots. Block/mutex sampling is approximate. Browser timings are separate local observations.\n")
	r.Text=b.String()
	return r
}
type cost struct{name,file string;line int64;self,total int64}
func analyze(name string,data []byte)string{
	p,err:=profile.ParseData(data)
	if err!=nil{return "\n"+name+": parse failed: "+err.Error()+"\n"}
	if len(p.SampleType)==0{return ""}
	index:=len(p.SampleType)-1
	// Go heap/allocs contain both in-use and allocated bytes.
	wanted:=map[string]string{"cpu":"cpu","heap":"inuse_space","allocs":"alloc_space","block":"delay","mutex":"delay","goroutine":"goroutine","threadcreate":"threadcreate"}[name]
	for i,t:=range p.SampleType{if t.Type==wanted{index=i;break}}
	functions:=make(map[string]*cost)
	stacks:=make(map[string]int64)
	var total int64
	for _,sample:=range p.Sample{
		if index>=len(sample.Value){continue}
		value:=sample.Value[index];if value<=0{continue};total+=value
		var stack []string
		seen:=make(map[string]bool)
		for _,location:=range sample.Location{
			for _,line:=range location.Line{
				if line.Function==nil||line.Function.Name==""{continue}
				f:=line.Function;key:=f.Name+" "+f.Filename+":"+strconv.FormatInt(f.StartLine,10)
				c:=functions[key];if c==nil{c=&cost{name:f.Name,file:f.Filename,line:line.Line};functions[key]=c}
				if !seen[key]{c.total+=value;seen[key]=true}
				if len(stack)==0{c.self+=value}
				stack=append(stack,f.Name)
			}
		}
		if len(stack)>0{for i,j:=0,len(stack)-1;i<j;i,j=i+1,j-1{stack[i],stack[j]=stack[j],stack[i]};stacks[strings.Join(stack," → ")]+=value}
	}
	ordered:=make([]*cost,0,len(functions));for _,c:=range functions{ordered=append(ordered,c)}
	var b strings.Builder
	unit:=p.SampleType[index].Unit
	fmt.Fprintf(&b,"\n## %s: %s (%s), total %d\n",name,p.SampleType[index].Type,unit,total)
	for _,flat:=range []bool{false,true}{
		sort.Slice(ordered,func(i,j int)bool{a,c:=ordered[i],ordered[j];if flat&&a.self!=c.self{return a.self>c.self};if a.total!=c.total{return a.total>c.total};return a.name<c.name})
		if flat{b.WriteString("\nTop self cost\n")}else{b.WriteString("\nTop cumulative cost\n")}
		b.WriteString("| Function | Self | Inclusive | Inclusive % | Source |\n|---|---:|---:|---:|---|\n")
		for _,c:=range ordered[:min(40,len(ordered))]{
			percent:=0.0;if total>0{percent=100*float64(c.total)/float64(total)}
			fmt.Fprintf(&b,"| %s | %s | %s | %.2f | %s:%d |\n",c.name,humanCost(c.self,unit),humanCost(c.total,unit),percent,c.file,c.line)
		}
	}
	keys:=make([]string,0,len(stacks));for k:=range stacks{keys=append(keys,k)}
	sort.Slice(keys,func(i,j int)bool{return stacks[keys[i]]>stacks[keys[j]]})
	b.WriteString("\nTop sampled call paths (root → leaf):\n")
	for _,k:=range keys[:min(25,len(keys))]{fmt.Fprintf(&b,"- %d %s: %s\n",stacks[k],unit,k)}
	return b.String()
}

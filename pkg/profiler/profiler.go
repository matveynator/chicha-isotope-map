// Package profiler provides an opt-in, bounded diagnostic session for Pelora.
package profiler

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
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
	"golang.org/x/crypto/bcrypt"
)

//go:embed dashboard.html
var dashboard []byte

const profileLimit = 8 << 20
const retention = 10 * time.Minute

type Service struct {
	passwordHash []byte
	authSlots chan struct{}
	version, driver string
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
	Text string
	Files map[string][]byte
	Error string
}
type observation struct {
	route string
	start time.Time
	elapsed time.Duration
}
type routeStats struct {
	count uint64
	total, maximum time.Duration
	bins [13]uint64
}
var latencyBounds = [...]time.Duration{
	time.Millisecond, 5*time.Millisecond, 10*time.Millisecond, 25*time.Millisecond,
	50*time.Millisecond, 100*time.Millisecond, 250*time.Millisecond, 500*time.Millisecond,
	time.Second, 2*time.Second, 5*time.Second, 15*time.Second,
}

func New(version, driver string, db *sql.DB) (*Service, error) {
	password := os.Getenv("PELORA_PROFILER_PASSWORD")
	if password == "" {
		var secret [24]byte
		if _, err := rand.Read(secret[:]); err != nil { return nil, err }
		password = hex.EncodeToString(secret[:])
		log.Printf("Profiler enabled: /profiler/ username=profiler password=%s (keep this log private)", password)
	} else {
		log.Print("Profiler enabled: /profiler/ username=profiler (password from PELORA_PROFILER_PASSWORD)")
	}
	// Bcrypt salts each verifier and deliberately makes password guessing expensive.
	// Reject overlong passwords rather than silently truncating them.
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("profiler password: %w", err)
	}
	s := &Service{passwordHash: hash, authSlots: make(chan struct{}, 2), version:version, driver:driver, db:db,
		commands:make(chan command), timings:make(chan observation, 2048), stop:make(chan struct{}), done:make(chan struct{})}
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
	var current state
	var routes map[string]*routeStats
	finished := make(chan *record, 1)
	expiry := time.NewTicker(time.Minute)
	defer expiry.Stop()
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
				current = state{Busy:true, Started:time.Now(), Seconds:c.seconds}
				routes = make(map[string]*routeStats)
				go func(started time.Time, seconds int, tracing bool) {
					finished <- s.capture(started, time.Duration(seconds)*time.Second, tracing)
				}(current.Started,c.seconds,c.trace)
			}
			c.reply <- current
		case event := <-s.timings:
			if !current.Busy || event.start.Before(current.Started) { continue }
			st := routes[event.route]
			if st == nil { st = &routeStats{}; routes[event.route] = st }
			st.count++
			st.total += event.elapsed
			st.maximum = max(st.maximum,event.elapsed)
			bin := sort.Search(len(latencyBounds),func(i int)bool{return event.elapsed <= latencyBounds[i]})
			st.bins[bin]++
		case result := <-finished:
			// Include observations already queued before the recording completed.
			for n:=len(s.timings); n>0; n-- {
				event:=<-s.timings
				if event.start.Before(current.Started) || event.start.Add(event.elapsed).After(result.Finished) { continue }
				st:=routes[event.route]
				if st==nil {st=&routeStats{};routes[event.route]=st}
				st.count++;st.total+=event.elapsed;st.maximum=max(st.maximum,event.elapsed)
				st.bins[sort.Search(len(latencyBounds),func(i int)bool{return event.elapsed<=latencyBounds[i]})]++
			}
			result.Text += formatRoutes(routes)
			current.Busy=false
			current.Report=result
			current.Error=result.Error
			routes=nil
		case <-expiry.C:
			if current.Report!=nil && time.Since(current.Report.Finished)>retention {current=state{}}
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
		defer func(){
			select {case s.timings<-observation{route:route,start:start,elapsed:time.Since(start)}:default:}
		}()
		ctx:=context.WithValue(r.Context(), serviceKey{},s)
		pprof.Do(ctx,pprof.Labels("route",route),func(ctx context.Context){next.ServeHTTP(w,r.WithContext(ctx))})
	})
}
type serviceKey struct{}

// Enabled and Stage keep the diagnostic dependency request-scoped, without global state.
func Enabled(ctx context.Context) bool {
	_,ok:=ctx.Value(serviceKey{}).(*Service)
	return ok
}
func Stage(ctx context.Context,name string,start time.Time,elapsed time.Duration){
	s,ok:=ctx.Value(serviceKey{}).(*Service)
	if !ok||elapsed<=0{return}
	switch name{
	case "markers/first-send","markers/sql-query","markers/sql-first-row","markers/sql-first-page","markers/cards",
		"filtered/first-send","filtered/sql-query","filtered/sql-first-row","filtered/sql-first-page","filtered/cards":
	default:return
	}
	select{case s.timings<-observation{route:"stage:"+name,start:start,elapsed:elapsed}:default:}
}
func routeName(path string)string{
	switch path {
	case "/", "/stream_markers", "/stream_filtered_markers", "/ws/environment", "/get_markers", "/stream_playback", "/realtime_history", "/upload":return path
	}
	for _,prefix:=range []string{"/api/cesium-terrain/","/static/","/trackid/","/s/","/api/","/desktop/","/profiler/"}{
		if strings.HasPrefix(path,prefix){if prefix=="/profiler/"{return "profiler"};return prefix+"*"}
	}
	return "other"
}
func formatRoutes(routes map[string]*routeStats)string{
	names:=make([]string,0,len(routes))
	for n:=range routes{names=append(names,n)}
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

func (s *Service) authorized(w http.ResponseWriter,r *http.Request)bool{
	host,_,_:=net.SplitHostPort(r.RemoteAddr)
	if r.TLS==nil && !net.ParseIP(host).IsLoopback(){http.Error(w,"Profiler requires HTTPS or direct loopback HTTP",http.StatusForbidden);return false}
	user,password,ok:=r.BasicAuth()
	valid := false
	if ok && user == "profiler" && len(password) <= 72 {
		// Limit concurrent expensive password checks on the public-facing endpoint.
		select {
		case s.authSlots <- struct{}{}:
			valid = bcrypt.CompareHashAndPassword(s.passwordHash, []byte(password)) == nil
			<-s.authSlots
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Profiler authentication busy", http.StatusTooManyRequests)
			return false
		}
	}
	if !valid {
		w.Header().Set("WWW-Authenticate", "Basic realm=\"Pelora profiler\", charset=\"UTF-8\"")
		http.Error(w,"Profiler authentication required",http.StatusUnauthorized);return false
	}
	return true
}
func (s *Service) ServeHTTP(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","no-store")
	w.Header().Set("X-Content-Type-Options","nosniff")
	w.Header().Set("X-Frame-Options","DENY")
	w.Header().Set("Referrer-Policy","no-referrer")
	if !s.authorized(w,r){return}
	switch r.URL.Path {
	case "/profiler/":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		w.Header().Set("Content-Type","text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy","default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		_,_=w.Write(dashboard)
	case "/profiler/record":
		if r.Method!=http.MethodPost{http.Error(w,"Method not allowed",405);return}
		origin,err:=url.Parse(r.Header.Get("Origin"))
		if err!=nil || origin.Host!=r.Host || r.Header.Get("X-Pelora-Profiler")!="1" || (r.TLS!=nil && origin.Scheme!="https") || (r.TLS==nil && origin.Scheme!="http"){
			http.Error(w,"Invalid origin",403);return
		}
		var req struct{Seconds int; Trace bool}
		if err:=json.NewDecoder(http.MaxBytesReader(w,r.Body,1024)).Decode(&req);err!=nil{http.Error(w,"Invalid request",400);return}
		switch req.Seconds{case 30,60,180,300:default:http.Error(w,"Invalid duration",400);return}
		s.respond(w,r,command{action:"record",seconds:req.Seconds,trace:req.Trace})
	case "/profiler/state":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		s.respond(w,r,command{action:"state"})
	case "/profiler/report","/profiler/archive":
		if r.Method!=http.MethodGet{http.Error(w,"Method not allowed",405);return}
		st,err:=s.exchange(r.Context(),command{action:"state"})
		if err!=nil || st.Report==nil{http.Error(w,"No completed report",404);return}
		if r.URL.Path=="/profiler/report"{
			w.Header().Set("Content-Type","text/plain; charset=utf-8")
			_,_=io.WriteString(w,st.Report.Text);return
		}
		w.Header().Set("Content-Type","application/zip")
		w.Header().Set("Content-Disposition","attachment; filename=pelora-profile.zip")
		z:=zip.NewWriter(w)
		if f,e:=z.Create("report.md");e==nil{_,_=io.WriteString(f,st.Report.Text)}
		for name,data:=range st.Report.Files{if f,e:=z.Create(name);e==nil{_,_=f.Write(data)}}
		_ = z.Close()
	default:http.NotFound(w,r)
	}
}
func (s *Service) respond(w http.ResponseWriter,r *http.Request,c command){
	st,err:=s.exchange(r.Context(),c)
	if err!=nil{http.Error(w,"Profiler unavailable",503);return}
	w.Header().Set("Content-Type","application/json")
	if c.action=="record" && st.Error!=""{w.WriteHeader(http.StatusConflict)}
	_ = json.NewEncoder(w).Encode(struct{Busy,Ready bool;Started time.Time;Seconds int;Error string}{st.Busy,st.Report!=nil,st.Started,st.Seconds,st.Error})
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
func (s *Service) capture(start time.Time,duration time.Duration,tracing bool)*record{
	r:=&record{Started:start,Files:make(map[string][]byte)}
	var b strings.Builder
	fmt.Fprintf(&b,"# Pelora performance report\n\nVersion: %s\nGo: %s\nPlatform: %s/%s\nDatabase: %s\nCPU count: %d\nGOMAXPROCS: %d\nStarted: %s\nRequested seconds: %.0f\n",s.version,runtime.Version(),runtime.GOOS,runtime.GOARCH,s.driver,runtime.NumCPU(),runtime.GOMAXPROCS(0),start.UTC().Format(time.RFC3339),duration.Seconds())
	if info,ok:=debug.ReadBuildInfo();ok{for _,v:=range info.Settings{if v.Key=="vcs.revision"||v.Key=="vcs.modified"{fmt.Fprintf(&b,"%s: %s\n",v.Key,v.Value)}}}
	fmt.Fprintf(&b,"\n## Runtime snapshots (DB wait and GC counters are cumulative)\nBefore: %s\n",s.runtimeSnapshot())
	before:=make(map[string][]byte)
	for _,name:=range []string{"allocs","block","mutex"}{if data,err:=snapshot(name);err==nil{before[name]=data}}
	schedulerBefore,_:=schedulerCounts()
	var cpu,traceBuf limitedBuffer
	if err:=pprof.StartCPUProfile(&cpu);err!=nil{r.Error=err.Error();r.Text=b.String()+"\nCPU profile failed: "+r.Error;r.Finished=time.Now();return r}
	// Pelora has no other block profiler; restore the normal disabled rate.
	runtime.SetBlockProfileRate(1000000)
	oldMutex:=runtime.SetMutexProfileFraction(10)
	var traceTimer *time.Timer
	var traceEnd <-chan time.Time
	traceActive:=false
	if tracing {
		if err:=trace.Start(&traceBuf);err==nil{traceActive=true;traceTimer=time.NewTimer(5*time.Second);traceEnd=traceTimer.C}else{fmt.Fprintf(&b,"Trace unavailable: %v\n",err)}
	}
	timer:=time.NewTimer(duration)
	ticker:=time.NewTicker(5*time.Second)
	defer timer.Stop();defer ticker.Stop()
	if traceTimer!=nil{defer traceTimer.Stop()}
recording:
	for{
		select{
		case <-s.stop:break recording
		case <-timer.C:break recording
		case <-traceEnd:trace.Stop();traceActive=false;traceEnd=nil
		case <-ticker.C:fmt.Fprintf(&b,"+%.1fs: %s\n",time.Since(start).Seconds(),s.runtimeSnapshot())
		}
	}
	if traceActive{trace.Stop()}
	pprof.StopCPUProfile()
	runtime.SetBlockProfileRate(0)
	runtime.SetMutexProfileFraction(oldMutex)
	r.Finished=time.Now()
	fmt.Fprintf(&b,"After: %s\nActual seconds: %.2f\n",s.runtimeSnapshot(),r.Finished.Sub(start).Seconds())
	b.WriteString(schedulerSummary(schedulerBefore))
	if !cpu.exceeded && cpu.Len()>0{r.Files["cpu.pprof"]=cpu.Bytes()}else{b.WriteString("CPU profile exceeded limit or was empty.\n")}
	if tracing && !traceBuf.exceeded && traceBuf.Len()>0{r.Files["runtime.trace"]=traceBuf.Bytes()}
	if tracing && traceBuf.exceeded{b.WriteString("Trace exceeded size limit; omitted.\n")}
	for _,name:=range []string{"heap","allocs","goroutine","block","mutex","threadcreate"}{
		data,err:=snapshot(name)
		if err!=nil{fmt.Fprintf(&b,"%s: %v\n",name,err);continue}
		if initial:=before[name];initial!=nil{
			diff,err:=deltaProfile(initial,data)
			if err!=nil{fmt.Fprintf(&b,"%s delta unavailable: %v; cumulative snapshot follows\n",name,err)}else{data=diff}
		}
		r.Files[name+".pprof"]=data
	}
	for _,name:=range []string{"cpu","heap","allocs","block","mutex","goroutine","threadcreate"}{
		if data:=r.Files[name+".pprof"];len(data)>0{b.WriteString(analyze(name,data))}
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
				if line.Function==nil{continue}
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
			fmt.Fprintf(&b,"| %s | %d | %d | %.2f | %s:%d |\n",c.name,c.self,c.total,percent,c.file,c.line)
		}
	}
	keys:=make([]string,0,len(stacks));for k:=range stacks{keys=append(keys,k)}
	sort.Slice(keys,func(i,j int)bool{return stacks[keys[i]]>stacks[keys[j]]})
	b.WriteString("\nTop sampled call paths (root → leaf):\n")
	for _,k:=range keys[:min(25,len(keys))]{fmt.Fprintf(&b,"- %d %s: %s\n",stacks[k],unit,k)}
	return b.String()
}

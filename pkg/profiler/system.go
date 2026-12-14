package profiler

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type systemSample struct{
	ElapsedMS float64
	CPU map[string][]uint64
	MemoryKB map[string]uint64
	ProcessKB map[string]uint64
	ProcessIO map[string]uint64
	Network map[string][]uint64
	Disks map[string][]uint64
	TCPRetrans uint64
	TCPAvailable bool
}
func numbers(fields []string)[]uint64{
	out:=make([]uint64,0,len(fields))
	for _,f:=range fields{n,e:=strconv.ParseUint(f,10,64);if e!=nil{return nil};out=append(out,n)}
	return out
}
func keyValues(data []byte,keys ...string)map[string]uint64{
	out:=make(map[string]uint64)
	for _,line:=range strings.Split(string(data),"\n"){
		k,v,ok:=strings.Cut(line,":");if !ok{continue}
		for _,wanted:=range keys{if k==wanted{fields:=strings.Fields(v);if len(fields)>0{if n,e:=strconv.ParseUint(fields[0],10,64);e==nil{out[k]=n}}}}
	}
	return out
}
func sampleSystem(start time.Time)systemSample{
	s:=systemSample{ElapsedMS:ms(time.Since(start))}
	if runtime.GOOS!="linux"{return s}
	if data,e:=os.ReadFile("/proc/stat");e==nil{
		s.CPU=make(map[string][]uint64)
		for _,line:=range strings.Split(string(data),"\n"){fields:=strings.Fields(line);if len(fields)>4&&strings.HasPrefix(fields[0],"cpu"){s.CPU[fields[0]]=numbers(fields[1:])}}
	}
	if data,e:=os.ReadFile("/proc/meminfo");e==nil{s.MemoryKB=keyValues(data,"MemTotal","MemAvailable","SwapTotal","SwapFree")}
	if data,e:=os.ReadFile("/proc/self/status");e==nil{s.ProcessKB=keyValues(data,"VmRSS","VmHWM","VmSwap")}
	if data,e:=os.ReadFile("/proc/self/io");e==nil{s.ProcessIO=keyValues(data,"read_bytes","write_bytes","syscr","syscw")}
	if data,e:=os.ReadFile("/proc/net/dev");e==nil{
		s.Network=make(map[string][]uint64)
		for _,line:=range strings.Split(string(data),"\n"){name,fields,ok:=strings.Cut(line,":");if ok&&len(s.Network)<64{s.Network[strings.TrimSpace(name)]=numbers(strings.Fields(fields))}}
	}
	if data,e:=os.ReadFile("/proc/diskstats");e==nil{
		s.Disks=make(map[string][]uint64)
		for _,line:=range strings.Split(string(data),"\n"){fields:=strings.Fields(line);if len(fields)>=14&&len(s.Disks)<128{s.Disks[fields[2]]=numbers(fields[3:])}}
	}
	if data,e:=os.ReadFile("/proc/net/snmp");e==nil{
		lines:=strings.Split(string(data),"\n")
		for i:=0;i+1<len(lines);i++{if strings.HasPrefix(lines[i],"Tcp:")&&strings.HasPrefix(lines[i+1],"Tcp:"){names:=strings.Fields(lines[i]);vals:=strings.Fields(lines[i+1]);for j,n:=range names{if n=="RetransSegs"&&j<len(vals){s.TCPRetrans,e=strconv.ParseUint(vals[j],10,64);s.TCPAvailable=e==nil}}}}
	}
	return s
}
func difference(a,b uint64)uint64{if b>=a{return b-a};return 0}
func systemSummary(samples []systemSample)string{
	if len(samples)<2{return "\n## System observations\nUnavailable.\n"}
	a,z:=samples[0],samples[len(samples)-1]
	var b strings.Builder
	b.WriteString("\n## System observations\nLinux /proc counters where supported; host or network namespace scope, not necessarily cgroup limits. Raw one-second samples: system.json. Disk and network devices may overlap; do not sum partitions and parent devices.\n")
	if len(z.CPU)==0{b.WriteString("Host CPU unavailable.\n")}
	for name,end:=range z.CPU{begin:=a.CPU[name];if len(begin)<8||len(end)<8{continue};var all uint64;for i:=0;i<8;i++{all+=difference(begin[i],end[i])};idle:=difference(begin[3],end[3])+difference(begin[4],end[4]);if all>0&&idle<=all{fmt.Fprintf(&b,"- %s busy %.1f%% (iowait %.1f%%)\n",name,100*float64(all-idle)/float64(all),100*float64(difference(begin[4],end[4]))/float64(all))}}
	fmt.Fprintf(&b,"- Host memory end (KiB): %v; process memory end (KiB): %v\n",z.MemoryKB,z.ProcessKB)
	for k,v:=range z.ProcessIO{if prev,ok:=a.ProcessIO[k];ok{fmt.Fprintf(&b,"- Process %s delta: %d\n",k,difference(prev,v))}}
	for name,v:=range z.Network{prev:=a.Network[name];if len(v)>=9&&len(prev)>=9{fmt.Fprintf(&b,"- Network %s: RX %d, TX %d bytes (namespace totals)\n",name,difference(prev[0],v[0]),difference(prev[8],v[8]))}}
	for name,v:=range z.Disks{prev:=a.Disks[name];if len(v)>=11&&len(prev)>=11{reads,writes:=difference(prev[0],v[0]),difference(prev[4],v[4]);if reads+writes==0{continue};fmt.Fprintf(&b,"- Disk %s: read ops %d, write ops %d, average operation time %.2f ms (kernel counters)\n",name,reads,writes,float64(difference(prev[3],v[3])+difference(prev[7],v[7]))/float64(reads+writes))}}
	if a.TCPAvailable&&z.TCPAvailable{fmt.Fprintf(&b,"- TCP retransmitted segments delta (namespace): %d\n",difference(a.TCPRetrans,z.TCPRetrans))}else{b.WriteString("- TCP retransmission counter unavailable.\n")}
	return b.String()
}

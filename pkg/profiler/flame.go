package profiler

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/google/pprof/profile"
)

type flameNode struct {
	Name string
	Value int64
	Children []*flameNode
}
// Keep the most expensive complete paths, not overlapping inclusive function totals.
// Root value remains the full CPU sample total; undisplayed paths are explicit.
func flameData(data []byte)([]byte,error){
	p,err:=profile.ParseData(data)
	if err!=nil{return nil,err}
	index:=-1
	for i,t:=range p.SampleType{if t.Type=="cpu"{index=i;break}}
	if index<0{return nil,errors.New("CPU sample type unavailable")}
	paths:=make(map[string]int64)
	var total int64
	for _,sample:=range p.Sample{
		if index>=len(sample.Value)||sample.Value[index]<=0{continue}
		value:=sample.Value[index];total+=value
		var stack []string
		for i:=len(sample.Location)-1;i>=0;i--{
			l:=sample.Location[i]
			for j:=len(l.Line)-1;j>=0;j--{
				if fn:=l.Line[j].Function;fn!=nil&&fn.Name!=""{stack=append(stack,fn.Name)}
			}
		}
		if len(stack)>0{paths[strings.Join(stack,"\n")]+=value}
	}
	keys:=make([]string,0,len(paths))
	for k:=range paths{keys=append(keys,k)}
	sort.Slice(keys,func(i,j int)bool{return paths[keys[i]]>paths[keys[j]]})
	root:=&flameNode{Name:"All sampled CPU",Value:total}
	var retained int64
	for _,key:=range keys[:min(120,len(keys))]{
		node:=root;value:=paths[key];retained+=value
		for _,name:=range strings.Split(key,"\n"){
			var child *flameNode
			for _,candidate:=range node.Children{if candidate.Name==name{child=candidate;break}}
			if child==nil{child=&flameNode{Name:name};node.Children=append(node.Children,child)}
			child.Value+=value;node=child
		}
	}
	if total>retained{root.Children=append(root.Children,&flameNode{Name:"Other / unsymbolized paths",Value:total-retained})}
	return json.Marshal(root)
}

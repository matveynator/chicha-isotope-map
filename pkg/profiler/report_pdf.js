/* Searchable A4 PDF, generated locally. English diagnostics use standard
 * PDF fonts; non-ASCII symbols are transliterated. No external dependencies. */
'use strict';
function buildPeloraReportPDF(markdown,browserPages=[],matched=[]){
  const W=595.28,H=841.89,M=43,C=W-2*M,bottom=H-47;
  const ink='0.10 0.17 0.23',muted='0.33 0.40 0.46',accent='0.08 0.38 0.41',
    pale='0.91 0.96 0.96',rule='0.82 0.87 0.89',white='1 1 1',stripe='0.96 0.97 0.98';
  const pages=[];let commands=[],y=0;
  function ascii(v){return String(v??'Unavailable').replace(/→/g,' -> ').replace(/≤/g,'<=').replace(/≥/g,'>=')
    .replace(/[–—−]/g,'-').replace(/µ/g,'u').replace(/…/g,'...').replace(/×/g,'x')
    .replace(/[“”]/g,'"').replace(/[‘’]/g,"'").replace(/[^\x20-\x7e\n]/g,'?');}
  function literal(v){return ascii(v).replace(/\n/g,' ').replace(/\\/g,'\\\\').replace(/\(/g,'\\(').replace(/\)/g,'\\)');}
  const n=v=>Number(v).toFixed(2);
  function rect(x,t,w,h,color){commands.push(color+' rg '+n(x)+' '+n(H-t-h)+' '+n(w)+' '+n(h)+' re f');}
  function line(x,t,end){commands.push(rule+' RG 0.6 w '+n(x)+' '+n(H-t)+' m '+n(end)+' '+n(H-t)+' l S');}
  function text(v,x,t,size=10,font='F1',color=ink){commands.push('BT /'+font+' '+n(size)+' Tf '+color+' rg 1 0 0 1 '+n(x)+' '+n(H-t-size)+' Tm ('+literal(v)+') Tj ET');}
  function width(s,size,font){
    if(font==='F3')return s.length*size*.6;
    let u=0;
    for(const c of s){if('ilI.,:;!| '.includes(c))u+=.30;else if('MW@%&'.includes(c))u+=.98;else if(/[A-Z0-9]/.test(c))u+=.73;else u+=.61;}
    return u*size*(font==='F2'?1.08:1);
  }
  function wrap(v,max,size,font='F1'){
    const out=[];
    for(const p of ascii(v).split('\n')){
      let current='';
      for(const token of p.split(/\s+/)){
        if(!token)continue;let part=token;
        if(current&&width(current+' '+part,size,font)<=max){current+=' '+part;continue;}
        if(current){out.push(current);current='';}
        while(width(part,size,font)>max&&part.length>1){
          let stop=1;while(stop<part.length&&width(part.slice(0,stop+1),size,font)<=max)stop++;
          out.push(part.slice(0,stop));part=part.slice(stop);
        }
        current=part;
      }
      out.push(current);
    }
    return out;
  }
  function flush(){
    if(!commands.length)return;
    line(M,H-38,W-M);text('PELORA / PERFORMANCE DIAGNOSTICS',M,H-30,8,'F2',muted);
    text('Page '+(pages.length+1),W-M-65,H-30,8,'F1',muted);
    pages.push(commands.join('\n')+'\n');commands=[];
  }
  function newPage(){flush();rect(0,0,W,7,accent);text('PELORA',M,22,10,'F2',accent);text('PERFORMANCE REPORT',M+65,22,10,'F1',muted);line(M,42,W-M);y=58;}
  function room(h){if(y+h>bottom)newPage();}
  function paragraph(v,size=10,color=ink,font='F1'){
    const step=size*1.38;
    for(const s of wrap(v,C,size,font)){room(step);text(s,M,y,size,font,color);y+=step;}
    y+=5;
  }
  function heading(v,level=2){
    const size=level===1?22:level===2?14:11,ls=wrap(v,C,size,'F2');
    room(ls.length*(size+5)+30);y+=level===1?3:12;
    if(level===2){line(M,y,W-M);y+=7;}
    for(const s of ls){text(s,M,y,size,'F2',level===1?ink:accent);y+=size+5;}y+=5;
  }
  function table(headers,rows,weights){
    if(!rows.length){paragraph('No recorded rows.',9,muted);return;}
    const cols=headers.length,ws=weights&&weights.length===cols?weights:Array(cols).fill(1);
    const widths=ws.map(w=>C*w/ws.reduce((a,b)=>a+b,0)),fs=cols>=7?7.4:8.2,step=fs*1.35,pad=5;
    const prepare=(row,font)=>headers.map((_,i)=>wrap(row[i]??'',Math.max(8,widths[i]-2*pad),fs,font));
    function paint(cells,isHead,alt){
      const height=Math.max(1,...cells.map(c=>c.length))*step+2*pad;
      rect(M,y,C,height,isHead?accent:alt?stripe:white);let x=M;
      for(let i=0;i<cols;i++){
        cells[i].forEach((s,j)=>text(s,x+pad,y+pad+j*step,fs,isHead?'F2':'F3',isHead?white:ink));x+=widths[i];
      }
      if(!isHead)line(M,y+height,W-M);y+=height;
    }
    const head=prepare(headers,'F2'),hh=Math.max(...head.map(c=>c.length))*step+2*pad;
    room(hh+34);paint(head,true,false);
    rows.forEach((row,i)=>{
      const cells=prepare(row,'F3'),count=Math.max(1,...cells.map(c=>c.length));let offset=0;
      while(offset<count){
        let maxLines=Math.floor((bottom-y-2*pad)/step);
        if(maxLines<1||(count-offset<=Math.floor((bottom-58-hh-2*pad)/step)&&count-offset>maxLines)){
          newPage();paint(head,true,false);maxLines=Math.floor((bottom-y-2*pad)/step);
        }
        const take=Math.min(maxLines,count-offset);
        paint(cells.map(c=>c.slice(offset,offset+take)),false,i%2===0);offset+=take;
      }
    });y+=8;
  }
  const lines=String(markdown||'').replace(/\r\n/g,'\n').split('\n');
  const field=k=>lines.find(s=>s.startsWith(k+': '))?.slice(k.length+2)||'Unavailable';
  const util=lines.find(s=>s.startsWith('CPU utilization estimate:'))||'';
  const processCPU=util.match(/([\d.]+)% of \d+ logical CPUs/)?.[1],cpuSeconds=util.match(/([\d.]+) sampled CPU seconds/)?.[1];
  const fmt=(v,u='')=>Number.isFinite(v)?Number(v).toLocaleString('en-US',{maximumFractionDigits:2})+u:'Unavailable';
  const bytes=v=>Number.isFinite(v)?(v>=1e6?fmt(v/1e6,' MB'):v>=1e3?fmt(v/1e3,' kB'):fmt(v,' B')):'Unavailable';
  const sec=v=>Number.isFinite(v)?fmt(v/1000,' s'):'Unavailable';
  const cells=s=>s.trim().slice(1,-1).split('|').map(v=>v.trim());
  const short=v=>String(v??'').replaceAll('github.com/matveynator/chicha-isotope-map/','pelora/').replace(/\/[^ ]*\/golang\.org\/toolchain@[^/]+\/src\//g,'Go/src/');
  function cpuRows(){
    const i=lines.findIndex(s=>s.startsWith('## cpu:'));if(i<0)return [];
    const j=lines.findIndex((s,k)=>k>i&&s==='Top cumulative cost');if(j<0)return [];
    const out=[];for(let k=j+1;k<lines.length;k++){const s=lines[k];if(!s.trim())continue;if(!s.startsWith('|'))break;if(!/^\|\s*(Function|---)/.test(s))out.push(cells(s));}return out;
  }
  const browserDuration=v=>v.client?.resource?.durationMS??v.client?.events?.find(e=>e.name==='sse-close')?.elapsedMS;
  newPage();heading('Performance diagnostic report',1);
  paragraph('Capture summary | Go runtime, HTTP delivery, cache and browser measurements.',11,muted);
  paragraph('Started: '+field('Started')+' | Platform: '+field('Platform'),10,ink,'F2');
  const duration=field('Actual seconds')==='Unavailable'?field('Requested seconds'):field('Actual seconds');
  const metrics=[['CAPTURE',duration+' s'],['PROCESS CPU',processCPU?processCPU+'% of all CPUs':'Unavailable'],['SAMPLED CPU',cpuSeconds?cpuSeconds+' s':'Unavailable'],['DEM MODEL',field('DEM model')]];
  const tile=(C-12)/2;
  for(let i=0;i<metrics.length;i+=2){
    room(61);
    for(let j=0;j<2;j++){const x=M+j*(tile+12);rect(x,y,tile,53,pale);text(metrics[i+j][0],x+11,y+9,8,'F2',accent);
      text(metrics[i+j][1].slice(0,28),x+11,y+23,15,'F2');}y+=61;
  }
  paragraph('Database: '+field('Database')+' | Go: '+field('Go')+' | Logical CPUs: '+field('CPU count'));
  paragraph('Git revision: '+field('Git revision'),9,muted);
  heading('CPU hotspots');
  const hot=cpuRows().slice(0,5);
  for(const row of hot){const share=Number(row[3]);if(!Number.isFinite(share))continue;
    const names=wrap(short(row[0]),C-65,8.5,'F2');room(names.length*11+23);
    for(const name of names){text(name,M,y,8.5,'F2');y+=11;}
    rect(M,y,C-70,7,stripe);rect(M,y,(C-70)*Math.max(0,Math.min(share,100))/100,7,accent);
    text(fmt(share,'%'),W-M-62,y-3,9,'F2');y+=18;
  }
  if(!hot.length)paragraph('No CPU hotspot table was captured.',9,muted);
  paragraph('Inclusive CPU shares overlap. They are not additive or equivalent to user-visible latency.',9,muted);
  heading('Slowest matched requests');
  if(matched.length)table(['Resource / route','Server wall','Browser duration','Body'],matched.slice(0,5).map(v=>[v.server?.Asset||v.server?.Route||'Unknown',sec(v.server?.DurationMS),sec(browserDuration(v)),bytes(v.server?.Bytes)]),[2.2,1,1.1,1]);
  else paragraph('No browser/server request matches available. This is not evidence of zero network delay.',9,muted);
  paragraph('The following pages present the server summary and selected browser evidence. Download Markdown and raw ZIP for complete diagnostics and exact stack traces.',9,muted);
  newPage();heading('Server diagnostics',1);
  for(let i=0;i<lines.length;i++){
    const s=lines[i].trim();if(!s||s.startsWith('# ')||s.charCodeAt(0)===96)continue;
    if(s.startsWith('## ')){heading(s.slice(3));continue;}
    if(s==='Top cumulative cost'||s==='Top self cost'){heading(s,3);continue;}
    if(s.startsWith('|')&&i+1<lines.length&&/^\|\s*:?-+/.test(lines[i+1])){
      let headers=cells(s),rows=[];i++;
      while(i+1<lines.length&&lines[i+1].trim().startsWith('|'))rows.push(cells(lines[++i]));
      let weights=null;
      if(headers[0]==='Function'){weights=[2.6,1.15,1.15,.62,2.1];rows=rows.map(r=>r.map(short));}
      else if(headers[0]==='Route')weights=[2.6,.65,1,1,1,.65,.65,.65];
      else if(headers[0]==='ID'&&headers.length===12){
        headers=['ID / resource','HTTP / encoding','Body bytes','Wall / first / write ms','Cancelled / failed'];
        rows=rows.map(r=>[r[0]+'\n'+(r[2]||r[1]),r[3]+'\n'+r[4]+' / '+(r[5]||'identity'),r[6],r[7]+' / '+r[8]+' / '+r[9],r[10]+' / '+r[11]]);weights=[2.7,1.3,1,1.6,1];
      }
      table(headers,rows,weights);continue;
    }
    paragraph(s,9.5);
  }
  newPage();heading('Browser diagnostics',1);
  paragraph('Page-relative measurements. Resource durations can overlap. Missing measurements are unavailable, not zero. Frame submission does not prove a marker is visible.',10,muted);
  if(!browserPages.length)paragraph('No browser samples captured. Reproduce the map operation in another tab during recording.');
  for(const page of browserPages){
    heading('Page '+(page.pageID||'unknown'));
    const marks=Object.entries(page.marks||{}).sort((a,b)=>a[1]-b[1]);
    if(marks.length)table(['Startup milestone','From navigation'],marks.map(([k,v])=>[k,sec(v)]),[3,1]);
    const timeline=(page.timeline||[]).filter(e=>/^(3d-|2d-|cesium-|viewport-|leaflet-|map-interface|visible-markers-complete|marker-frame)/.test(e.name));
    const selected=[...new Set([...timeline.slice(0,18),...timeline.slice(-18)])];
    paragraph('Selected action milestones: '+selected.length+' of '+timeline.length+' retained; browser events lost: '+fmt(page.lostEvents)+'. Resource buffer full: '+String(page.bufferFull??'unknown')+'.');
    if(selected.length)table(['Action','Page time','Load / mode'],selected.map(e=>[e.name,sec(e.atMS),[e.load,e.mode].filter(v=>v!==undefined).join(' / ')||'-']),[3,1,1]);
    const counters=Object.entries(page.counters||{});
    if(counters.length){heading('Counters and queue peaks',3);table(['Metric','Value'],counters.map(([k,v])=>[k,fmt(v)]),[3,1]);}
    if(page.navigation){heading('Navigation timings',3);table(['Metric','Value'],Object.entries(page.navigation).map(([k,v])=>[k,k.endsWith('MS')?sec(v):String(v??'Unavailable')]),[3,1]);}
    const resources=Object.entries(page.resources||{});
    if(resources.length){heading('Resource groups',3);table(['Type','Count','Known bytes','Unknown sizes','Max duration'],resources.map(([k,v])=>[k,fmt(v.count),bytes(v.knownTransferBytes??v.transferBytes),fmt(v.unknownTransferCount),sec(v.maxMS)]),[1.2,.7,1.1,1,1]);}
    const slow=(page.slowResources||[]).slice(0,15);
    if(slow.length){heading('Slow browser resources',3);table(['Resource','Protocol','Duration','TTFB','Encoded / decoded'],slow.map(v=>[v.name,v.protocol||'Unavailable',sec(v.durationMS),sec(v.ttfbMS),bytes(v.encodedBytes)+' / '+bytes(v.decodedBytes)]),[2.3,1,1,1,1.6]);}
  }
  heading('Matched server and browser requests');
  paragraph('Matched by request ID when available; cached responses can refer to an earlier capture. Server write time includes buffering and backpressure, not pure network RTT.',10,muted);
  if(matched.length)table(['Request ID / resource','Server wall / write','Browser duration','Response'],matched.slice(0,20).map(v=>[v.id+'\n'+(v.server?.Asset||v.server?.Route||'Unknown'),sec(v.server?.DurationMS)+' / '+sec(v.server?.WriteMS),sec(browserDuration(v)),bytes(v.server?.Bytes)+' / '+(v.server?.Status??'unknown')+(v.server?.Cancelled?' / cancelled':'')+(v.server?.WriteFailed?' / write failed':'')]),[2.3,1.3,1,1.6]);
  else paragraph('No matched requests available.');
  flush();
  // ASCII content streams keep byte counts and cross-reference offsets exact.
  const objects=[null,'<< /Type /Catalog /Pages 2 0 R >>','',
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>','<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>','<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>'];
  const kids=[];
  for(const stream of pages){
    const id=objects.length;kids.push(id+' 0 R');
    objects.push('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 '+W+' '+H+'] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >> >> /Contents '+(id+1)+' 0 R >>');
    objects.push('<< /Length '+stream.length+' >>\nstream\n'+stream+'endstream');
  }
  objects[2]='<< /Type /Pages /Count '+pages.length+' /Kids ['+kids.join(' ')+'] >>';
  let output='%PDF-1.4\n',offsets=[0];
  for(let i=1;i<objects.length;i++){offsets.push(output.length);output+=i+' 0 obj\n'+objects[i]+'\nendobj\n';}
  const xref=output.length;output+='xref\n0 '+objects.length+'\n0000000000 65535 f \n';
  for(let i=1;i<offsets.length;i++)output+=String(offsets[i]).padStart(10,'0')+' 00000 n \n';
  output+='trailer\n<< /Size '+objects.length+' /Root 1 0 R >>\nstartxref\n'+xref+'\n%%EOF\n';
  return new TextEncoder().encode(output);
}

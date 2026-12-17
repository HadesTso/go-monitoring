'use strict';
const el = id => document.getElementById(id);
function node(tag, text, cls) {
  const item = document.createElement(tag);
  if (text != null) item.textContent = text;
  if (cls) item.className = cls;
  return item;
}
const labels = {running:'运行中', ok:'成功', error:'失败'};
const colors = ['#5472e5','#36b6a1','#9c88e7','#eaac56','#489ec8'];
const clock = ms => new Date(ms).toTimeString().slice(0,8);
const duration = us => us >= 1e6 ? (us/1e6).toFixed(2)+' s' : (us/1000).toFixed(2)+' ms';
function elapsed(ms) {
  const seconds = Math.floor(ms / 1000);
  const parts = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60];
  return parts.map(part => String(part).padStart(2, '0')).join(':');
}
let data, paused = false, selected = null, page = 0, seconds = 60;
const pageSize = 10;

// 用实际采样时间定位数据，刚启动时只展示已采集的区间。
function chart(title, color, value, unit, digits) {
  const panel = node('div',null,'chart');
  panel.style.setProperty('--tone',color);
  const readout = node('div',null,'readout');
  const current = node('b','—');
  const note = node('span');
  readout.append(current,node('span',unit),note);
  const canvas = node('canvas');
  const tip = node('div',null,'tooltip');
  tip.hidden = true;
  canvas.setAttribute('role','img');
  panel.append(node('div',title,'metric'),readout,canvas,tip);
  el('charts').append(panel);
  let pointer = null;
  canvas.onpointermove = e => { pointer=e.offsetX; draw(); };
  canvas.onpointerleave = () => { pointer=null; draw(); };
  function draw() {
    if (!data) return;
    const last = data.samples.at(-1);
    const samples = data.samples.filter(s => s.at >= last.at-seconds*1000);
    const values = samples.map(value);
    const high = Math.max(...values);
    const start = Math.min(samples[0].at, last.at-1000);
    current.textContent = value(last).toFixed(digits);
    note.textContent = title === 'GC 次数' ? '累计暂停 '+(last.pause/1e6).toFixed(1)+' ms' : '峰值 '+high.toFixed(digits)+' '+unit;
    canvas.setAttribute('aria-label', title+' '+current.textContent+unit+'，'+note.textContent);
    const width = canvas.clientWidth, height = canvas.clientHeight;
    const dpr = window.devicePixelRatio || 1;
    canvas.width = width*dpr;
    canvas.height = height*dpr;
    const ctx = canvas.getContext('2d');
    ctx.scale(dpr,dpr);
    const left = 36, right = width-5, bottom = height-23;
    const peak = Math.max(high,1);
    const max = Math.ceil(peak*1.08 / 2)*2;
    const x = s => left+(s.at-start)/(last.at-start)*(right-left);
    const y = s => bottom-(bottom-9)*value(s)/max;
    ctx.font = '11px -apple-system, sans-serif';
    ctx.fillStyle = '#62738a';
    ctx.strokeStyle = '#e1e7ef';
    ctx.setLineDash([3,4]);
    for (let i=0; i<=2; i++) {
      const row = bottom-i*(bottom-9)/2;
      ctx.beginPath();ctx.moveTo(left,row);ctx.lineTo(right,row);ctx.stroke();
      ctx.fillText(String(max*i/2),0,row+3,left-4);
    }
    for (let i=0;i<=2;i++) {
      ctx.textAlign = ['left','center','right'][i];
      ctx.fillText(clock(start+(last.at-start)*i/2),left+(right-left)*i/2,height-2);
    }
    ctx.setLineDash([]);
    ctx.beginPath();
    samples.forEach(s => ctx.lineTo(x(s),y(s)));
    ctx.lineWidth=2;ctx.strokeStyle=color;ctx.stroke();
    const fill=ctx.createLinearGradient(0,0,0,bottom);
    fill.addColorStop(0,color+'40');fill.addColorStop(1,color+'02');
    ctx.lineTo(right,bottom);ctx.lineTo(x(samples[0]),bottom);ctx.fillStyle=fill;ctx.fill();
    let focus=last;
    tip.hidden=pointer===null;
    if (pointer!==null) {
      focus=samples.reduce((a,b)=>Math.abs(x(a)-pointer)<Math.abs(x(b)-pointer)?a:b);
      tip.textContent=clock(focus.at)+' · '+value(focus).toFixed(digits)+' '+unit;
      tip.style.left=Math.max(8,Math.min(width-tip.offsetWidth+12,pointer-53))+'px';
    }
    ctx.beginPath();ctx.arc(x(focus),y(focus),4,0,Math.PI*2);ctx.fillStyle=color;ctx.fill();ctx.strokeStyle='white';ctx.stroke();
  }
  return draw;
}
const charts = [chart('CPU 利用率','#d2802c',s=>s.cpu||0,'%',1),chart('堆内存','#3d65df',s=>s.heap/1048576,'MiB',2),chart('Goroutine','#009c88',s=>s.goroutines,'个',0),chart('GC 次数','#8256d5',s=>s.gc,'次',0)];
const drawCharts = () => charts.forEach(draw=>draw());
window.addEventListener('resize',drawCharts);
for (const button of el('range').children) {
  button.onclick=()=>{
    seconds=Number(button.value);
    for (const other of el('range').children) other.setAttribute('aria-pressed',String(other===button));
    drawCharts();
  };
}

function status(call) {return node('span',labels[call.result],'status '+call.result);}
function segment(step,total,index) {
  const bar=node('span',null,'segment');
  bar.style.setProperty('--tone',colors[index%colors.length]);
  bar.style.width=Math.min(100,step.duration_us*100/Math.max(total,1))+'%';
  bar.title=step.name+' · '+duration(step.duration_us);
  return bar;
}
function detail(call) {
  const summary=node('div',null,'summary');
  summary.append(status(call),node('span','#'+call.id),node('span',clock(call.start)+' 开始'),node('b',duration(call.total_us)));
  const box=el('detail-content');
  box.replaceChildren(node('h3',call.point),summary,node('strong','阶段耗时'));
  if (!call.stages?.length) box.append(node('p','暂未记录阶段'));
  call.stages?.forEach((step,i)=>{
    const row=node('div',null,'stage');
    const text=node('div',null,'summary');
    text.append(node('span',step.name),node('b',duration(step.duration_us)));
    const track=node('div',null,'track');
    track.append(segment(step,call.total_us,i));
    row.append(text,track);box.append(row);
  });
  if (call.truncated) box.append(node('p','仅展示前 16 个阶段'));
}
el('close').onclick=()=>el('detail').close();
el('detail').onclose=()=>{selected=null;};
function renderCalls() {
  if (!data) return;
  const query=el('query').value.trim().toLowerCase();
  const state=el('state').value;
  const filtered=data.calls.filter(c=>c.point.toLowerCase().includes(query) && (!state||c.result===state) && c.total_us>=Number(el('slow').value)*1000);
  const pages=Math.ceil(filtered.length/pageSize);
  page=Math.min(page,Math.max(0,pages-1));
  const start=page*pageSize;
  el('prev').disabled=page===0;
  el('next').disabled=page+1>=pages;
  el('page-label').textContent=filtered.length ? (start+1)+'–'+Math.min(filtered.length,start+pageSize)+' / '+filtered.length+' 条' : '0 条';
  el('empty').hidden=filtered.length>0;
  el('empty').textContent=data.calls.length?'没有符合条件的调用，请调整筛选条件':'等待任务调用，请在已注册的观察点调用 Begin';
  // 复用行节点，避免每秒刷新时打断键盘焦点。
  const rows=el('rows');
  const shown=filtered.slice(start,start+pageSize);
  while (rows.children.length>shown.length) rows.lastChild.remove();
  shown.forEach((call,index)=>{
    let row=rows.children[index];
    if (!row) {
      row=node('tr');
      for(let i=0;i<6;i++) row.append(node('td'));
      row.cells[5].append(node('button','查看','inspect'));
      rows.append(row);
    }
    const cells=row.cells;
    cells[0].textContent=call.point;cells[0].title=call.point;
    cells[1].replaceChildren(status(call));
    cells[2].textContent=clock(call.start);
    cells[3].textContent=duration(call.total_us);
    const track=node('div',null,'track');
    call.stages?.forEach((step,i)=>track.append(segment(step,call.total_us,i)));
    cells[4].replaceChildren(track);
    cells[5].firstChild.setAttribute('aria-label','查看 '+call.point+' 第 '+call.id+' 次调用');
    row.onclick=()=>{selected=call.id;detail(call);el('detail').showModal();};
  });
  if (selected!==null) {
    const current=data.calls.find(call=>call.id===selected);
    if (current) {
      detail(current);
    } else {
      el('detail-content').append(node('p','此调用已移出最近 100 条记录，以上为最后一次快照。'));
      selected=null;
    }
  }
}
for (const key of ['query','state','slow']) el(key).oninput=()=>{page=0;renderCalls();};
el('prev').onclick=()=>{page--;renderCalls();};
el('next').onclick=()=>{page++;renderCalls();};

function render() {
  el('updated').textContent=clock(data.samples.at(-1).at)+' 更新';
  const info=['PID '+data.pid,data.go,data.platform,'已监控 '+elapsed(data.uptime_ms)];
  el('meta').replaceChildren(...info.map(s=>node('span',s)));
  for (const key of ['running','success','failed']) el(key).textContent=data[key].toLocaleString();
  el('total').textContent=(data.running+data.success+data.failed).toLocaleString();
  drawCharts();renderCalls();
}
function connection(text,cls) {
  const badge=el('connection');
  if (badge.textContent!==text) badge.textContent=text;
  badge.className=cls;
}
let timer, controller;
async function refresh() {
  const request=new AbortController();
  controller=request;
  const timeout=setTimeout(()=>request.abort(),3500);
  try {
    const response=await fetch('/api/snapshot',{headers:{'X-Monitoring':'dashboard'},signal:request.signal});
    if (!response.ok) throw new Error('offline');
    const snapshot=await response.json();
    if (controller!==request || paused) return;
    if (data && (snapshot.pid!==data.pid || snapshot.uptime_ms<data.uptime_ms)) el('detail').close();
    data=snapshot;
    render();connection('实时更新','ok');
  } catch {
    if (controller===request && !paused) connection('连接中断，重试中','error');
  } finally {
    clearTimeout(timeout);
    if (controller===request && !paused) timer=setTimeout(refresh,1000);
  }
}
el('pause').onclick=()=>{
  paused=!paused;
  clearTimeout(timer);controller?.abort();
  el('pause').querySelector('span').textContent=paused?'恢复刷新':'暂停刷新';
  el('pause').querySelector('path').setAttribute('d',paused?'M5 4 16 10 5 16Z':'M6 4v12M14 4v12');
  connection(paused?'已暂停':'连接中','');
  if (!paused) refresh();
};
refresh();

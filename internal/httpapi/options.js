'use strict';
(() => {
  const $ = id => document.getElementById(id);
  const base = document.querySelector('meta[name="app-base"]').content;
  const valid = value => typeof value === 'number' && Number.isFinite(value);
  const when = value => value ? new Date(value).toLocaleString('zh-CN', {timeZone:'Asia/Shanghai', hour12:false}) : '—';
  const gamma = value => valid(value) ? value.toFixed(6) : '—';
  const escape = value => String(value ?? '').replace(/[&<>"']/g, char => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[char]));
  const labels = {ok:'正常', partial:'部分数据缺失', stale:'数据已过期', unavailable:'等待采集'};
  // The cadence comes from the API so the copy cannot drift from the collector.
  const cadence = seconds => Number.isFinite(seconds) && seconds >= 60 && seconds % 60 === 0 ? '每 '+(seconds/60)+' 分钟更新' : Number.isFinite(seconds) && seconds > 0 ? '每 '+seconds+' 秒更新' : '自动更新';
  const color = token => getComputedStyle(document.documentElement).getPropertyValue('--' + token).trim();
  let latest = null, controller, sequence = 0;
  // Keep polling even when the very first request fails, then adopt the server cadence.
  let cadenceSeconds = 60, refreshTimer = null;
  function scheduleRefresh() {
    const next = Math.max(15, cadenceSeconds) * 1000;
    if (refreshTimer && refreshTimer.ms === next) return;
    if (refreshTimer) clearInterval(refreshTimer.id);
    refreshTimer = {ms: next, id: setInterval(() => { if (!document.hidden && !controller) load(true); }, next)};
  }
  let hoverWidth = 0, chartPlot = null, chartView = null, drag = null;

  function lowerBound(times, at) {
    let lo = 0, hi = times.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      if (times[mid] < at) lo = mid + 1; else hi = mid;
    }
    return lo;
  }

  // Parse each minute once. A rolling refresh replaces the overlapping tail,
  // including any samples that arrived after the previous read.
  function chartSeries({points, ...series}, cached, from, since) {
    const first = cached ? lowerBound(cached.times, from) : 0;
    const keep = cached ? Math.max(0, lowerBound(cached.times, since) - first) : 0;
    const times = new Float64Array(keep + points.length), values = new Float64Array(times.length);
    if (keep) {
      times.set(cached.times.subarray(first, first + keep));
      values.set(cached.values.subarray(first, first + keep));
    }
    let count = keep;
    for (const point of points) {
      const at = Date.parse(point.time);
      if (!valid(at) || !valid(point.gamma)) continue;
      times[count] = at;
      values[count++] = point.gamma;
    }
    let peak = 0;
    for (let i = 0; i < count; i++) peak = Math.max(peak, Math.abs(values[i]));
    return {...series, times:times.subarray(0,count), values:values.subarray(0,count), peak};
  }

  // Only batch canvas strokes sharing a pixel. Preserve extrema, gaps and the
  // full resolution arrays used by zoom and tooltips.
  function drawSeries(ctx, {times, values}, x, y, width, maxGap) {
    const first = Math.max(0, lowerBound(times, chartView.start) - 1);
    const end = Math.min(times.length, lowerBound(times, chartView.end) + 1);
    const dots = end - first <= width / 4;
    ctx.beginPath();
    for (let i = first; i < end;) {
      const px = x(times[i]), py = y(values[i]);
      const gap = i === first || times[i]-times[i-1] > maxGap;
      if (gap) ctx.moveTo(px,py); else ctx.lineTo(px,py);
      if (dots || (gap && (i+1 === end || times[i+1]-times[i] > maxGap))) {
        ctx.fillRect(px-1.5,py-1.5,3,3);
      }
      let next = i+1, min = i, max = i;
      while (next < end && times[next]-times[next-1] <= maxGap && x(times[next]) < Math.floor(px)+1) {
        if (values[next] < values[min]) min = next;
        if (values[next] > values[max]) max = next;
        next++;
      }
      if (next > i+1) {
        for (const j of [Math.min(min,max), Math.max(min,max), next-1]) {
          ctx.lineTo(x(times[j]),y(values[j]));
        }
      }
      i = next;
    }
    ctx.stroke();
  }

  function draw(data) {
    const canvas = $('options-chart'), bounds = canvas.getBoundingClientRect(), dpr = devicePixelRatio || 1;
    const width = Math.max(1, bounds.width), height = Math.max(1, bounds.height);
    canvas.width = Math.round(width*dpr); canvas.height = Math.round(height*dpr);
    const ctx = canvas.getContext('2d'); ctx.scale(dpr,dpr); ctx.font = '11px system-ui';
    hoverWidth = width; $('options-tooltip').hidden = true;
    const maximum = data.series.reduce((max,s)=>Math.max(max,s.peak),.05)*1.12;
    const plot = {left:width<500?48:66, right:width-18, top:28, bottom:height-40};
    // On a new installation show the actual collected span, without fabricating earlier history.
    const earliest = data.series.reduce((at,s)=>Math.min(at,s.times[0] ?? Infinity),Infinity);
    const start = Number.isFinite(earliest) ? Math.max(Date.parse(data.from), earliest-30000) : Date.parse(data.from);
    const end = Math.max(start+60000, Date.parse(data.to));
    if (!chartView || chartView.hours !== data.hours) chartView = {hours:data.hours, start, end, interacted:false};
    chartView.baseStart = start; chartView.baseEnd = end;
    if (!chartView.interacted) {chartView.start=start;chartView.end=end;}
    const fullSpan = Math.max(60000, end-start), minSpan = Math.min(fullSpan, 60*60000);
    const clampView = () => {
      const span = Math.min(fullSpan, Math.max(minSpan, chartView.end-chartView.start));
      chartView.start = Math.max(start, Math.min(end-span, chartView.start)); chartView.end = chartView.start+span;
    };
    clampView();
    chartPlot = plot;
    const viewStart = chartView.start, viewEnd = chartView.end;
    const x = at => plot.left+(at-viewStart)/(viewEnd-viewStart)*(plot.right-plot.left);
    const y = value => plot.top+(maximum-value)/(2*maximum)*(plot.bottom-plot.top);
    ctx.strokeStyle=color('chart-grid'); ctx.fillStyle=color('muted');
    for (let i=0;i<5;i++) {
      const value=maximum-i*maximum/2, yy=y(value);
      ctx.beginPath(); ctx.moveTo(plot.left,yy); ctx.lineTo(plot.right,yy); ctx.stroke();
      ctx.fillText(value.toFixed(4),3,yy+4);
    }
    const ticks=width<500?3:7;
    for (let i=0;i<ticks;i++) {
      const at=viewStart+(viewEnd-viewStart)*i/(ticks-1), xx=x(at);
      ctx.strokeStyle=color('chart-grid'); ctx.beginPath(); ctx.moveTo(xx,plot.top); ctx.lineTo(xx,plot.bottom); ctx.stroke();
      const date=new Date(at), span=viewEnd-viewStart;
      const text=span>48*3600000?date.toLocaleDateString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit'}):span>24*3600000?date.toLocaleString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}):date.toLocaleTimeString('zh-CN',{timeZone:'Asia/Shanghai',hour:'2-digit',minute:'2-digit',hour12:false});
      ctx.fillText(text,Math.max(plot.left,Math.min(plot.right-ctx.measureText(text).width,xx-ctx.measureText(text).width/2)),height-12);
    }
    ctx.strokeStyle=color('options-zero'); ctx.lineWidth=1.5; ctx.beginPath(); ctx.moveTo(plot.left,y(0)); ctx.lineTo(plot.right,y(0)); ctx.stroke();
    ctx.fillStyle=color('options-zero'); ctx.fillText('0 轴',plot.right-30,y(0)-7);
    ctx.save(); ctx.beginPath(); ctx.rect(plot.left,plot.top,plot.right-plot.left,plot.bottom-plot.top); ctx.clip();
    for (const series of data.series) {
      const lineColor=color(series.underlying==='BTC'?'options-btc':'options-eth');
      ctx.strokeStyle=lineColor; ctx.fillStyle=lineColor; ctx.lineWidth=2;
      drawSeries(ctx, series, x, y, plot.right-plot.left, cadenceSeconds*1500);
    }
    ctx.restore();
    if (!data.measured) {ctx.fillStyle=color('muted');ctx.fillText('等待 Deribit Gamma 采集 · 历史从本服务采集起累计',plot.left+8,plot.top+25);}
    canvas.dataset.points=data.measured; canvas.dataset.rangeStart=new Date(viewStart).toISOString(); canvas.dataset.rangeEnd=new Date(viewEnd).toISOString();
  }

  function render(raw, since) {
    const series = raw.series.map(s => chartSeries(s, since && latest.data.series.find(old=>old.symbol===s.symbol), Date.parse(raw.from), since));
    const measured = series.reduce((sum,s)=>sum+s.times.length,0);
    const data = {...raw,series,measured};
    latest={data};
    if (Number.isFinite(data.refresh_seconds)&&data.refresh_seconds>0) cadenceSeconds=data.refresh_seconds;
    scheduleRefresh();
    $('options-method').textContent=data.method;
    $('options-status').textContent='已加载 '+measured+' 个点 · '+cadence(data.refresh_seconds);
    $('options-window').textContent='窗口 '+data.hours+' 小时 · 分钟数据保留 '+data.retention_days+' 天 · 查询截止 '+when(data.to)+' · 历史起始 '+when(data.available_from);
    $('options-rows').innerHTML=data.series.map(series=>{
      const point=series.latest;
      const sourceTime=Date.parse(point?.source_to)>0?point.source_to:point?.time;
      const state=[labels[series.state]||series.state,series.last_error?'本次采集失败 · 保留上次成功数据：'+series.last_error:point?.warning||''].filter(Boolean).join(' · ');
      return '<tr><td>'+escape(series.symbol)+'</td><td>'+escape(series.underlying)+'</td><td class="'+(series.underlying==='BTC'?'options-btc':'options-eth')+'">'+gamma(point?.gamma)+'</td><td>'+escape(point?point.contracts+' / '+point.selected_contracts+'（有持仓 '+point.eligible_contracts+'）':'—')+'</td><td class="'+(series.state==='ok'?'buy':'warning')+'">'+escape(state)+'</td><td title="采集完成 '+escape(when(point?.time))+'">'+when(sourceTime)+'</td></tr>';
    }).join('');
    draw(data);
  }

  async function load(automatic=false) {
    if (!$('options-filters').reportValidity()) return;
    controller?.abort(); controller=new AbortController();
    const current=++sequence;
    const signal=controller.signal;
    $('options-refresh').setAttribute('aria-busy','true');
    $('options-status').textContent='正在读取 Deribit Gamma…';
    try {
      const hours = Number($('options-hours').value);
      const params = new URLSearchParams({hours});
      let since = null;
      if (hours > 336) {
        params.set('compact','1');
        if (automatic && latest?.data.hours === hours) {
          since = Date.parse(latest.data.to) - 5*60000;
          params.set('since',since);
        }
      }
      const response=await fetch(base+'api/v1/options?'+params,{signal,cache:'no-store',credentials:'same-origin'});
      if(response.status===401){location.assign(base);return;}
      const packet=await response.json();
      if (!response.ok) throw new Error(packet.detail||'HTTP '+response.status);
      if (current!==sequence) return;
      if (!Array.isArray(packet?.data?.series) || packet.data.series.length!==2) throw new Error('期权数据响应无效');
      $('options-error').hidden=true; render(packet.data,since);
    } catch(error) {
      if(signal.aborted||current!==sequence) return;
      $('options-error').textContent='期权更新失败：'+error.message;
      $('options-error').hidden=false;
      $('options-status').textContent='更新失败 · '+(latest?'保留上次 '+latest.data.hours+' 小时窗口数据':'等待有效数据');
    } finally {
      if (current===sequence) {
        controller=null;
        $('options-refresh').removeAttribute('aria-busy');
      }
    }
  }

  $('options-filters').addEventListener('submit',event=>{event.preventDefault();load();});
  $('options-hours').addEventListener('change',()=>load());
  $('options-chart').addEventListener('pointerdown',event=>{
    if (event.button!==0 || !chartView || !chartPlot) return;
    const rect=event.currentTarget.getBoundingClientRect(), px=(event.clientX-rect.left)*hoverWidth/rect.width;
    if (px<chartPlot.left || px>chartPlot.right) return;
    drag={x:px,start:chartView.start,end:chartView.end}; chartView.interacted=true;
    event.currentTarget.classList.add('is-panning'); event.currentTarget.setPointerCapture?.(event.pointerId); event.preventDefault();
  });
  $('options-chart').addEventListener('pointermove',event=>{
    if (!latest || !chartView || !chartPlot) return;
    const rect=event.currentTarget.getBoundingClientRect(),px=(event.clientX-rect.left)*hoverWidth/rect.width;
    if (drag && chartView && chartPlot) {
      const shift=-(px-drag.x)/(chartPlot.right-chartPlot.left)*(drag.end-drag.start);
      chartView.start=drag.start+shift; chartView.end=drag.end+shift; draw(latest.data); return;
    }
    const tooltip=$('options-tooltip');
    const at=chartView.start+(px-chartPlot.left)/(chartPlot.right-chartPlot.left)*(chartView.end-chartView.start);
    const nearby=[];
    for (const {symbol,times,values} of latest.data.series) {
      const next=lowerBound(times,at);
      const i=next>0 && (next===times.length || at-times[next-1]<times[next]-at) ? next-1 : next;
      if (i<times.length && times[i]>=chartView.start && times[i]<=chartView.end) {
        nearby.push(symbol+' '+gamma(values[i])+' · '+when(times[i]));
      }
    }
    if (!nearby.length) {tooltip.hidden=true;return;}
    tooltip.textContent=nearby.join('\n');
    tooltip.hidden=false; tooltip.style.left=Math.max(8,Math.min(rect.width-tooltip.offsetWidth-8,px+12))+'px'; tooltip.style.top='12px';
  });
  const endDrag=event=>{drag=null;$('options-chart').classList.remove('is-panning');try{$('options-chart').releasePointerCapture?.(event.pointerId);}catch{}};
  $('options-chart').addEventListener('pointerup',endDrag); $('options-chart').addEventListener('pointercancel',endDrag);
  $('options-chart').addEventListener('wheel',event=>{
    if (!chartView || !chartPlot || !latest) return;
    const rect=event.currentTarget.getBoundingClientRect(), px=(event.clientX-rect.left)*hoverWidth/rect.width;
    if (px<chartPlot.left || px>chartPlot.right) return;
    event.preventDefault(); chartView.interacted=true;
    const ratio=(px-chartPlot.left)/(chartPlot.right-chartPlot.left), span=chartView.end-chartView.start;
    const anchor=chartView.start+ratio*span, next=Math.min(chartView.baseEnd-chartView.baseStart,Math.max(Math.min(60*60000,chartView.baseEnd-chartView.baseStart),span*(event.deltaY<0?.8:1.25)));
    chartView.start=anchor-ratio*next; chartView.end=chartView.start+next; draw(latest.data);
  },{passive:false});
  $('options-chart').addEventListener('dblclick',event=>{event.preventDefault();if(!chartView)return;chartView.interacted=false;draw(latest.data);});
  $('options-chart').addEventListener('pointerleave',()=>{if(!drag)$('options-tooltip').hidden=true;});
  const repaint=()=>{if(latest)draw(latest.data);};
  window.addEventListener('resize',repaint); window.addEventListener('themechange',repaint);
  scheduleRefresh(); load();
})();

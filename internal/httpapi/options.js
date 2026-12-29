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
  let latest = null, controller, sequence = 0, insightsTimeout;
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

  const sampleStep = () => cadenceSeconds * 1000;
  const isGap = (a, b) => b - a > sampleStep() * 1.5;

  // Keep gap connectors separate from measurements, including when both
  // endpoints are outside the zoomed viewport. Never expand year-long arrays.
  function drawSeries(ctx, {times, values}, x, y, width) {
    const first = Math.max(0, lowerBound(times, chartView.start) - 1);
    const end = Math.min(times.length, lowerBound(times, chartView.end) + 1);
    const dots = end - first <= width / 4;
    const connectors = new Path2D();
    let hasGaps = false;
    ctx.beginPath();
    for (let i = first; i < end;) {
      const px = x(times[i]), py = y(values[i]);
      const gap = i === first || isGap(times[i-1], times[i]);
      if (i > first && gap) {
        connectors.moveTo(x(times[i-1]), y(values[i-1]));
        connectors.lineTo(px, py);
        hasGaps = true;
      }
      if (gap) ctx.moveTo(px,py); else ctx.lineTo(px,py);
      if (dots || (gap && (i+1 === end || isGap(times[i], times[i+1])))) {
        ctx.fillRect(px-1.5,py-1.5,3,3);
      }
      let next = i+1, min = i, max = i;
      while (next < end && !isGap(times[next-1], times[next]) && x(times[next]) < Math.floor(px)+1) {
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
    if (hasGaps) {
      ctx.save();
      ctx.globalAlpha = 0.55;
      ctx.stroke(connectors);
      ctx.restore();
    }
    return hasGaps;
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
    const start = Number.isFinite(earliest) ? Math.max(Date.parse(data.from), earliest) : Date.parse(data.from);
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
    const span=viewEnd-viewStart, day=86400000, offset=8*3600000;
    const ticks=width<500?3:7;
    // Align multi-day labels with midnight in Beijing, not arbitrary hours.
    const midnight=Math.ceil((viewStart+offset)/day)*day-offset;
    const tickStep=span>2*day ? Math.ceil(span/(ticks*day))*day : span/(ticks-1);
    for (let i=0;i<ticks;i++) {
      const at=(span>2*day ? midnight : viewStart)+i*tickStep, xx=x(at);
      if (at>viewEnd) break;
      ctx.strokeStyle=color('chart-grid'); ctx.beginPath(); ctx.moveTo(xx,plot.top); ctx.lineTo(xx,plot.bottom); ctx.stroke();
      const date=new Date(at);
      const text=span>48*3600000?date.toLocaleDateString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit'}):span>24*3600000?date.toLocaleString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}):date.toLocaleTimeString('zh-CN',{timeZone:'Asia/Shanghai',hour:'2-digit',minute:'2-digit',hour12:false});
      ctx.fillText(text,Math.max(plot.left,Math.min(plot.right-ctx.measureText(text).width,xx-ctx.measureText(text).width/2)),height-12);
    }
    ctx.strokeStyle=color('options-zero'); ctx.lineWidth=1.5; ctx.beginPath(); ctx.moveTo(plot.left,y(0)); ctx.lineTo(plot.right,y(0)); ctx.stroke();
    ctx.fillStyle=color('options-zero'); ctx.fillText('0 轴',plot.right-30,y(0)-7);
    ctx.save(); ctx.beginPath(); ctx.rect(plot.left,plot.top,plot.right-plot.left,plot.bottom-plot.top); ctx.clip();
    let hasGaps = false;
    for (const series of data.series) {
      const lineColor=color(series.underlying==='BTC'?'options-btc':'options-eth');
      ctx.strokeStyle=lineColor; ctx.fillStyle=lineColor; ctx.lineWidth=2;
      if (drawSeries(ctx, series, x, y, plot.right-plot.left)) hasGaps = true;
    }
    $('options-gap-note').hidden = !hasGaps;
    ctx.restore();
    if (!data.measured) {ctx.fillStyle=color('muted');ctx.fillText('等待 Deribit Gamma 采集 · 历史从本服务采集起累计',plot.left+8,plot.top+25);}
    canvas.dataset.points=data.measured; canvas.dataset.rangeStart=new Date(viewStart).toISOString(); canvas.dataset.rangeEnd=new Date(viewEnd).toISOString();
  }

  const fmt = n => valid(n) ? n.toLocaleString('en-US',{maximumFractionDigits:2,minimumFractionDigits:2}) : '—';
  const signed = n => (n>0?'+':'')+fmt(n);
  const usd = n => valid(n) ? (Math.abs(n)>=10000?signed(n/10000)+' 万':signed(n))+' 美元' : '—';
  const stamp = t => Date.parse(t)>0 ? when(t) : '—';
  const direction = n => n>0?'负转正':'正转负';
  const tone = n => n>0?'buy':n<0?'sell':'muted';
  const distance = (mark,k) => valid(mark)&&valid(k) ? signed(mark-k)+' 点 · '+signed(100*(mark-k)/mark)+'%' : '距离暂缺';

  function plan(i,now) {
    const {mark,flip,wall,net}=i;
    const wait = msg => ['等待确认',msg,'wait'];
    if (i.state!=='ok' || !valid(mark) || !valid(net)) return wait('行情或期权链不完整，暂停使用旧点位，等待下一次有效采样。');
    if (!valid(flip) || !valid(wall) || !valid(i.projected) || !valid(i.iv)) return wait('缺少有效 Flip、Wall、到期分布或 IV，暂不依据期权结构开仓。');
    if (now-Date.parse(i.settlement)<900000 || Date.parse(i.next_expiry)-now<=1800000)
      return wait('交割窗口内减少新增敞口，暂停逆势补仓。交割 15 分钟后复核新 Flip 和 Wall。');
    if (Math.abs(mark-flip)<=mark*.01)
      return wait('距 Flip 不足或等于 1%，暂停逆势加仓。等待价格离开 '+fmt(flip/1.01)+' – '+fmt(flip/.99)+'，再核对两次同号快照。');
    if (!i.confirmed || !net) return wait('等两次完整快照同号并离开 Flip 缓冲区。下一根 15 分钟收盘前不追单。');
    if (net<0) return ['负 GEX · 防范波动放大','不逆势补仓。15 分钟收盘突破 '+fmt(Math.max(mark,wall))+' 后回踩企稳才观察做多，跌破 '+fmt(Math.min(mark,wall))+' 后反抽受阻才观察做空。重回原区间则取消。',''];
    const lo=Math.min(flip,wall),hi=Math.max(flip,wall);
    if (mark>lo && mark<hi)
      return ['正 GEX · 等待区间确认','上沿 '+fmt(hi)+' 附近不追多，下沿 '+fmt(lo)+' 附近不追空。仅在 15 分钟收回区间且离开 Flip 缓冲区后观察回归，目标先看中点 '+fmt((hi+lo)/2)+'。收在区间外则取消。',''];
    if (mark===wall) return wait('正在测试 Gamma Wall，等待 15 分钟收盘及回测确认，避免触价反手。');
    return ['正 GEX · 观察突破回测','价格已在两处关键位'+(mark>hi?'上方，15 分钟回踩 '+fmt(hi)+' 守住再观察做多，收回其下则取消。':'下方，15 分钟反抽 '+fmt(lo)+' 受阻再观察做空，收回其上则取消。'),''];
  }

  function showInsights(data) {
    clearTimeout(insightsTimeout);
    insightsTimeout=setTimeout(()=>{
      $('options-alert').hidden=true;
      $('options-insights').textContent='实时分析已过期，等待刷新后再确认操作建议。';
    }, 4*60000);
    const now=Date.parse(data.to), alerts=[];
    const line=(label,body)=>'<div class="option-line"><span>'+label+'</span><b>'+body+'</b></div>';
    const tile=(label,value,detail)=>'<div><span class="muted">'+label+'</span><strong>'+value+'</strong><span class="muted">'+detail+'</span></div>';
    $('options-insights').innerHTML=['ETH','BTC'].map(asset=>{
      const s=data.series.find(v=>v.symbol===asset+'USDT');
      const i=s?.insights||{}, {mark,net,flip,wall,iv,projected,before,after,crossing}=i;
      const move=valid(iv)&&valid(mark)?mark*iv/Math.sqrt(365):null;
      const delta=before&&after?usd(after.net-before.net):'样本不足';
      const at=Date.parse(i.next_expiry);
      const change=valid(net)&&valid(projected)&&net*projected<0;
      const recent=crossing && now-Date.parse(crossing.time)<=900000;
      const crossingText=crossing?stamp(crossing.time)+' · '+direction(crossing.net):i.history_ok?'可用样本中未见翻转':'暂无可用历史';
      if (recent) alerts.push(asset+' 净 GEX '+crossingText);
      let deribit='—';
      if (valid(s?.latest?.gamma)) deribit=(s.latest.gamma>0?'+':'')+gamma(s.latest.gamma)+' · '+(labels[s.state]||'未知');
      if (s?.state==='ok') {
        for (let j=s.times.length-1;j>0 && s.times[j]>=now-900000;j--) {
          if (s.times[j]-s.times[j-1]<=120000 && s.values[j]*s.values[j-1]<0) {
            alerts.push(asset+' Deribit Gamma '+when(s.times[j])+' · '+direction(s.values[j]));
            break;
          }
        }
      }
      const [title,advice,style]=plan(i,now);
      const state=i.state==='ok'&&valid(mark)?(net>0?'正 GEX':net<0?'负 GEX':'零 GEX'):i.state==='ok'?'标记价缺失':labels[i.state]||'等待采集';
      const future=at>now?stamp(i.next_expiry)+' · '+Math.ceil((at-now)/60000)+' 分钟后':'等待更新';
      return '<article class="surface option-card" id="options-'+asset.toLowerCase()+'">'+
        '<header><h2 class="options-'+asset.toLowerCase()+'">'+asset+'USDT</h2><span class="option-price">'+fmt(mark)+'</span><span class="option-tag '+tone(net)+'">'+state+'</span></header>'+
        '<p class="muted">标记价 '+stamp(i.mark_time)+' · 期权链 '+stamp(i.chain_time)+'</p>'+
        line('币安净 GEX',usd(net))+line('Deribit Gamma',deribit)+
        '<div class="option-levels">'+tile('Gamma Flip',fmt(flip),distance(mark,flip))+tile('Gamma Wall',fmt(wall),distance(mark,wall))+
        tile('24h 预期波幅',valid(move)?'±'+fmt(move)+' 点':'—',valid(move)?fmt(mark-move)+' – '+fmt(mark+move)+' · IV '+fmt(iv*100)+'%':'缺少有效报价')+'</div>'+
        line('净 GEX 翻转 · 24h',crossingText)+
        '<div class="option-delivery"><h3>下次交割 · 静态估算</h3><p class="muted">'+future+'</p>'+
        line('到期合约净 GEX',usd(i.expiring))+line('当前 → 剔除后',usd(net)+' → '+usd(projected))+
        (change?'<p class="option-notice">预计'+direction(projected)+'，交割后重新确认方向，勿沿用旧点位。</p>':'')+'</div>'+
        '<div class="option-delivery"><h3>上次交割 · 实测净 GEX</h3><p class="muted">'+stamp(i.settlement)+' · 前后各 15 分钟内</p>'+
        line('交割前 · '+stamp(before?.time),usd(before?.net))+line('交割后 · '+stamp(after?.time),usd(after?.net))+
        line('实测变化',delta+(before&&after&&before.net*after.net<0?' · '+direction(after.net):''))+'</div>'+
        '<div class="option-plan '+style+'"><h3>操作参考 · '+title+'</h3><p>'+advice+'</p></div></article>';
    }).join('');
    const alert=$('options-alert'), message=alerts.join('　｜　');
    if (message!==alert.textContent) alert.textContent=message;
    alert.hidden=!message;
  }

  function render(raw, since) {
    const series = raw.series.map(s => chartSeries(s, since && latest.data.series.find(old=>old.symbol===s.symbol), Date.parse(raw.from), since));
    const measured = series.reduce((sum,s)=>sum+s.times.length,0);
    const data = {...raw,series,measured};
    latest={data};
    showInsights(data);
    if (Number.isFinite(data.refresh_seconds)&&data.refresh_seconds>0) cadenceSeconds=data.refresh_seconds;
    scheduleRefresh();
    $('options-method').textContent=data.method;
    $('options-status').textContent='已加载 '+measured+' 个点 · '+cadence(data.refresh_seconds);
    $('options-window').textContent='窗口 '+data.hours+' 小时 · 分钟数据保留 '+data.retention_days+' 天 · 查询截止 '+when(data.to)+' · 历史起始 '+when(data.available_from);
    $('options-rows').innerHTML=data.series.map(series=>{
      const point=series.latest;
      const sourceTime=Date.parse(point?.source_to)>0?point.source_to:point?.time;
      const state=[labels[series.state]||series.state,series.last_error?'本次采集失败 · 保留上次成功数据：'+series.last_error:point?.warning||''].filter(Boolean).join(' · ');
      const breakdown=point?.inverse_contracts || point?.usdc_contracts
        ? '反向 '+(point.inverse_contracts || 0)+' · USDC '+(point.usdc_contracts || 0)
        : '有持仓 '+point?.eligible_contracts;
      const coverage=point?point.contracts+' / '+point.selected_contracts+'（'+breakdown+'）':'—';
      return '<tr><td>'+escape(series.symbol)+'</td><td>'+escape(series.underlying)+'</td><td class="'+(series.underlying==='BTC'?'options-btc':'options-eth')+'">'+gamma(point?.gamma)+'</td><td>'+escape(coverage)+'</td><td class="'+(series.state==='ok'?'buy':'warning')+'">'+escape(state)+'</td><td title="采集完成 '+escape(when(point?.time))+'">'+when(sourceTime)+'</td></tr>';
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
      clearTimeout(insightsTimeout);
      $('options-alert').hidden=true;
      $('options-insights').textContent='实时分析更新失败，已暂停操作建议。下次刷新将自动重试。';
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
    if (px<chartPlot.left || px>chartPlot.right) {tooltip.hidden=true;return;}
    const at=chartView.start+(px-chartPlot.left)/(chartPlot.right-chartPlot.left)*(chartView.end-chartView.start);
    const nearby=[];
    for (const {symbol,times,values} of latest.data.series) {
      const next=lowerBound(times,at);
      if (next>0 && next<times.length && isGap(times[next-1], times[next])) {
        const left=times[next-1], right=times[next];
        const minute=left+Math.round((at-left)/sampleStep())*sampleStep();
        if (minute>left && minute<right) {
          const estimate=values[next-1]+(values[next]-values[next-1])*(minute-left)/(right-left);
          nearby.push(symbol+' '+gamma(estimate)+'（线性估算） · '+when(minute));
          continue;
        }
      }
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
  document.addEventListener('visibilitychange',()=>{
    if (!document.hidden && !controller && (!latest || Date.now()-Date.parse(latest.data.to)>cadenceSeconds*1000)) load(true);
  });
  scheduleRefresh(); load();
})();

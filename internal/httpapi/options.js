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
  const color = token => getComputedStyle($('options-chart')).getPropertyValue('--' + token).trim();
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
  function chartSeries({points, ...series}, cached, from, since, price=false) {
    const first = cached ? lowerBound(cached.times, from) : 0;
    const keep = cached ? Math.max(0, lowerBound(cached.times, since) - first) : 0;
    const times = new Float64Array(keep + points.length), values = new Float64Array(times.length);
    const quality = new Uint8Array(times.length);
    if (keep) {
      times.set(cached.times.subarray(first, first + keep));
      values.set(cached.values.subarray(first, first + keep));
      quality.set(cached.quality.subarray(first, first + keep));
    }
    let count = keep;
    for (const point of points) {
      const at = price ? point[0] : Date.parse(point.time);
      const value = price ? point[1] : point.gamma;
      if (!valid(at) || !valid(value) || (price && value<=0)) continue;
      times[count] = at;
      if (!price && !point.invalid && (!point.state || point.state==='ok')) {
        quality[count] = point.usdc_contracts>0 ? 2 : 1;
      }
      values[count++] = value;
    }
    return {...series, times:times.subarray(0,count), values:values.subarray(0,count), quality:quality.subarray(0,count)};
  }

  const sampleStep = () => cadenceSeconds * 1000;
  const isGap = (a, b) => b - a > sampleStep() * 1.5;

  // Keep gap connectors separate from measurements, including when both
  // endpoints are outside the zoomed viewport. Never expand year-long arrays.
  function drawSeries(ctx, {times, values}, x, y, width, connectGaps=true) {
    const first = Math.max(0, lowerBound(times, chartView.start) - 1);
    const end = Math.min(times.length, lowerBound(times, chartView.end) + 1);
    const dots = end - first <= width / 4;
    const connectors = new Path2D();
    let hasGaps = false;
    ctx.beginPath();
    for (let i = first; i < end;) {
      const px = x(times[i]), py = y(values[i]);
      const gap = i === first || isGap(times[i-1], times[i]);
      if (connectGaps && i > first && gap) {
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

  const hiddenSymbols = new Set(['ETHUSDT']);
  const minuteOf = t => Math.floor(t/60000)*60000;
  function openAt(prices, at) {
    const t=minuteOf(at), i=lowerBound(prices.times,t);
    return prices.times[i]===t ? prices.values[i] : null;
  }

  const continuous = ({times,quality},i) => i>0 && quality[i] && quality[i]===quality[i-1] &&
    minuteOf(times[i])-minuteOf(times[i-1])===60000;
  function findCrossings(series) {
    const {times,values,quality}=series;
    const events=[];
    let previous=0;
    for (let i=0;i<times.length;i++) {
      if (!continuous(series,i)) previous=0;
      if (!quality[i] || values[i]===0) continue;
      if (previous*values[i]<0) events.push(times[i]);
      previous=values[i];
    }
    return events;
  }

  function chartAxis(ctx, series, plot, top, bottom, price=false) {
    let low=price?Infinity:0, high=price?-Infinity:0;
    for (const {times,values} of series) {
      const first=Math.max(0,lowerBound(times,chartView.start)-(price?0:1));
      const end=Math.min(times.length,lowerBound(times,chartView.end+1)+(price?0:1));
      for (let i=first;i<end;i++) {
        low=Math.min(low,values[i]);
        high=Math.max(high,values[i]);
      }
    }
    ctx.fillStyle=color('muted');
    if (low===Infinity) {
      ctx.fillText('当前区间暂无 BTC 价格',plot.left+8,top+24);
      return null;
    }
    const pad=Math.max((high-low)*.06,price ? .05 : .001);
    low-=pad; high+=pad;
    const y=value=>top+(high-value)/(high-low)*(bottom-top);
    ctx.strokeStyle=color('chart-grid');
    const raw=(high-low)/3, unit=10**Math.floor(Math.log10(raw));
    const step=[1,1.5,2,2.5,3,4,5,6,7.5,10].find(n=>n*unit>=raw)*unit;
    for (let i=Math.ceil(low/step);i<=Math.floor(high/step);i++) {
      const value=i*step, yy=y(value);
      ctx.beginPath();ctx.moveTo(plot.left,yy);ctx.lineTo(plot.right,yy);ctx.stroke();
      const label=price?String(Number(value.toFixed(2))):(value>0?'+':'')+Number(value.toFixed(5));
      ctx.fillText(label,3,yy+4,plot.left-7);
    }
    return y;
  }

  function drawCrossings(ctx, data, x, zero, priceY) {
    const {btc,prices,crossings}=data;
    const enabled=!hiddenSymbols.has('BTCUSDT');
    const first=lowerBound(crossings,chartView.start), end=enabled?lowerBound(crossings,chartView.end+1):first;
    const up=color('cross-up'), down=color('cross-down');
    let rises=0;
    ctx.save();
    ctx.setLineDash([4,4]);
    ctx.lineWidth=1.25;
    for (let j=first;j<end;j++) {
      const at=crossings[j], px=x(at), rising=btc.values[lowerBound(btc.times,at)]>0;
      if (rising) rises++;
      ctx.strokeStyle=ctx.fillStyle=rising?up:down;
      const price=openAt(prices,at);
      if (priceY && price!==null) {
        const py=priceY(price);
        ctx.globalAlpha=.68;
        ctx.beginPath();ctx.moveTo(px,zero);ctx.lineTo(px,py);ctx.stroke();
        ctx.globalAlpha=1;
        ctx.beginPath();ctx.arc(px,py,3,0,2*Math.PI);ctx.fill();
      }
      ctx.beginPath();ctx.arc(px,zero,3.5,0,2*Math.PI);ctx.fill();
    }
    ctx.restore();
    $('options-count').textContent=enabled?'穿越 '+(end-first)+' 次':'';
    $('options-up').textContent=enabled?'▲ 上穿 '+rises+' 次':'';
    $('options-down').textContent=enabled?'▼ 下穿 '+(end-first-rises)+' 次':'';
    $('options-crossings').hidden=!enabled;
    if (!$('options-crossings').open) return;
    const rows=[];
    for (let j=end-1;j>=first && rows.length<12;j--) {
      const at=crossings[j], value=btc.values[lowerBound(btc.times,at)], price=openAt(prices,at);
      const change=minutes=>{
        const after=openAt(prices,at+minutes*60000);
        return price && after ? paperReturn((after/price-1)*100) : '—';
      };
      rows.push('<tr><td>'+when(at)+'</td><td class="'+tone(value)+'">'+(value>0?'▲ 上穿':'▼ 下穿')+
        '</td><td>'+gamma(value)+'</td><td>'+fmt(price)+'</td><td>'+change(15)+'</td><td>'+change(60)+'</td></tr>');
    }
    $('options-cross-rows').innerHTML=rows.join('') || '<tr><td colspan="6">当前视窗未检测到穿越</td></tr>';
  }

  function draw(data) {
    const canvas = $('options-chart'), bounds = canvas.getBoundingClientRect(), dpr = devicePixelRatio || 1;
    const width = Math.max(1, bounds.width), height = Math.max(1, bounds.height);
    canvas.width = Math.round(width*dpr); canvas.height = Math.round(height*dpr);
    const ctx = canvas.getContext('2d'); ctx.scale(dpr,dpr); ctx.font = '11px system-ui';
    hoverWidth = width; $('options-tooltip').hidden = true;
    const visible = data.series.filter(s => !hiddenSymbols.has(s.symbol));
    const plot = {left:width<500?48:66, right:width-18, top:28, bottom:Math.round(height*.56)};
    const priceTop=plot.bottom+20, priceBottom=height-40;
    const day=86400000, offset=8*3600000, to=Date.parse(data.to);
    const today=$('options-today').getAttribute('aria-pressed')==='true' && data.hours===24;
    // On a new installation show the actual collected span, without fabricating earlier history.
    const earliest = data.series.reduce((at,s)=>Math.min(at,s.times[0] ?? Infinity),Infinity);
    const start = today ? Math.floor((to+offset)/day)*day-offset :
      Number.isFinite(earliest) ? Math.max(Date.parse(data.from), earliest) : Date.parse(data.from);
    const end = Math.max(start+60000, to);
    if (!chartView || chartView.hours !== data.hours || chartView.today!==today || (today && chartView.baseStart!==start)) {
      chartView = {hours:data.hours, start, end, today, interacted:false};
    }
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
    const y=chartAxis(ctx,visible,plot,plot.top,plot.bottom);
    const priceY=chartAxis(ctx,[data.prices],plot,priceTop,priceBottom,true);
    const span=viewEnd-viewStart;
    const beijing=t=>new Date(t+offset).toISOString().slice(5,16).replace('T',' ');
    const a=beijing(viewStart), b=beijing(viewEnd);
    $('options-period').textContent=a+' – '+(a.slice(0,5)===b.slice(0,5)?b.slice(6):b);
    $('options-top-label').textContent=visible.length?'上图为 '+visible.map(s=>s.underlying).join(' / ')+' Gamma':'';
    ctx.strokeStyle=color('chart-grid'); ctx.fillStyle=color('muted');
    const ticks=width<500?3:Math.min(10,Math.floor(width/110));
    const stepMinutes=[1,2,5,10,15,30,60,120,180,240,360,480,720,1440].find(n=>n*60000>=span/ticks);
    const tickStep=stepMinutes?stepMinutes*60000:Math.ceil(span/(ticks*day))*day;
    const firstTick=Math.ceil((viewStart+offset)/tickStep)*tickStep-offset;
    for (let at=firstTick;at<=viewEnd;at+=tickStep) {
      const xx=x(at);
      ctx.strokeStyle=color('chart-grid'); ctx.beginPath(); ctx.moveTo(xx,plot.top);ctx.lineTo(xx,priceBottom);ctx.stroke();
      const date=new Date(at);
      const text=span>48*3600000?date.toLocaleDateString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit'}):span>24*3600000?date.toLocaleString('zh-CN',{timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}):date.toLocaleTimeString('zh-CN',{timeZone:'Asia/Shanghai',hour:'2-digit',minute:'2-digit',hour12:false});
      ctx.fillText(text,Math.max(plot.left,Math.min(plot.right-ctx.measureText(text).width,xx-ctx.measureText(text).width/2)),height-12);
    }
    ctx.strokeStyle=color('options-zero'); ctx.lineWidth=1.5; ctx.beginPath(); ctx.moveTo(plot.left,y(0)); ctx.lineTo(plot.right,y(0)); ctx.stroke();
    ctx.save(); ctx.beginPath(); ctx.rect(plot.left,plot.top,plot.right-plot.left,plot.bottom-plot.top); ctx.clip();
    let hasGaps = false;
    for (const series of visible) {
      const lineColor=color(series.underlying==='BTC'?'options-gamma':'options-eth');
      ctx.strokeStyle=lineColor; ctx.fillStyle=lineColor; ctx.lineWidth=1.8;
      if (drawSeries(ctx, series, x, y, plot.right-plot.left)) hasGaps = true;
    }
    $('options-gap-note').hidden = !hasGaps;
    ctx.restore();
    if (priceY) {
      ctx.save();ctx.beginPath();ctx.rect(plot.left,priceTop,plot.right-plot.left,priceBottom-priceTop);ctx.clip();
      ctx.strokeStyle=ctx.fillStyle=color('options-price');ctx.lineWidth=1.8;
      drawSeries(ctx,data.prices,x,priceY,plot.right-plot.left,false);
      ctx.restore();
    }
    drawCrossings(ctx,data,x,y(0),priceY);
    if (!visible.length) {
      ctx.fillStyle=color('muted');
      ctx.fillText('点击下方币对图例显示曲线',plot.left+8,plot.top+25);
    } else if (!visible.some(s => s.times.length)) {ctx.fillStyle=color('muted');ctx.fillText('等待 Deribit Gamma 采集 · 历史从本服务采集起累计',plot.left+8,plot.top+25);}
    gex?.sync(chartView);
    canvas.dataset.points=data.measured; canvas.dataset.rangeStart=new Date(viewStart).toISOString(); canvas.dataset.rangeEnd=new Date(viewEnd).toISOString();
  }

  const fmt = n => valid(n) ? n.toLocaleString('en-US',{maximumFractionDigits:2,minimumFractionDigits:2}) : '—';
  const signed = n => (n>0?'+':'')+fmt(n);
  const usd = n => valid(n) ? (Math.abs(n)>=10000?signed(n/10000)+' 万':signed(n))+' 美元' : '—';
  const stamp = t => Date.parse(t)>0 ? when(t) : '—';
  const direction = n => n>0?'负转正':'正转负';
  const tone = n => n>0?'buy':n<0?'sell':'muted';
  const distance = (mark,k) => valid(mark)&&valid(k) ? signed(mark-k)+' 点 · '+signed(100*(mark-k)/mark)+'%' : '距离暂缺';

  const shortTime = t => Date.parse(t)>0 ? new Date(t).toLocaleTimeString('zh-CN',{
    timeZone:'Asia/Shanghai',hour:'2-digit',minute:'2-digit',hour12:false
  }) : '—';

  function plan(i,line) {
    const {state,deribit,price:p={}}=i.plan||{};
    const up=p.direction==='up', level=fmt(p.level), test=up?'回踩企稳':'反抽受阻';
    const gammaCheck={aligned:'与币安净 GEX 同号',divergent:'与币安净 GEX 异号',neutral:'零值或方向暂缺',unavailable:'缺失、过期或不完整'}[deribit]||'等待采集';
    const check=valid(p.level) && ['up','down'].includes(p.direction) && state==='confirmed' && p.state==='held' && p.volume_ok && deribit==='aligned';
    const title=check?(up?'看多 · 回踩企稳':'看空 · 反抽受阻'):'观望';
    const barrier=i.net>0?(up?Math.max(i.flip,i.wall):Math.min(i.flip,i.wall)):i.wall;
    const notes={
      incomplete:'标记价、期权链或到期数据不完整，暂停判断。',
      delivery:'交割窗口内暂停判断，交割 15 分钟后重新核对。',
      near_flip:'距 Flip 不超过 1%，等待价格离开 '+fmt(i.flip/1.01)+' – '+fmt(i.flip/.99)+' 并通过两次快照确认。',
      gex:'等待连续两次完整的币安净 GEX 快照同号，且均离开 Flip 缓冲区。',
      deribit:deribit==='divergent'?'两个平台的 Gamma 符号有分歧，暂不确认方向。':'等待有效的非零 Deribit Gamma 样本。',
      candles:'15 分钟行情不完整，等待补齐后重算。',
      range:'等待 15 分钟 K 线放量收在区间外，再核对回测。',
      timeout:'后续 3 根 K 线均未确认回测，等待新突破。',
      weak:'突破时成交额不足前 8 根均值的 1.5 倍，等待新的放量突破。',
      failed:'收盘已回到突破位另一侧，原信号失效。',
      reversed:'标记价已回到突破位另一侧，暂停确认。',
      expired:'此前突破已过期或跨越交割，等待新突破。',
      mark:'等待本次收盘后的标记价更新。',
      retest:'等待 '+level+' 附近的'+test+'，仅在后续 15 分钟 K 线收盘后确认。',
      barrier:'等待收盘价与标记价同时位于 '+fmt(barrier)+(up?' 上方。':' 下方。')
    };
    const message=check?'放量突破及回测均已确认。'+(up?'收盘回落至 ':'收盘反弹至 ')+level+(up?' 或以下':' 或以上')+'则失效。':notes[state]||'等待完整数据。';
    let rows='';
    if (valid(p.close)) {
      const breakout=p.break_at?shortTime(p.break_at)+(up?' 上破 ':' 下破 ')+level+' · 收于 '+fmt(p.break_close):'未突破';
      const result={range:'等待突破',weak:'量能不足',retest:'等待'+test,held:shortTime(p.retest_at)+' '+test,failed:'已失效',timeout:'已超时'}[p.state]||'等待确认';
      rows=line('15 分钟收盘 · '+shortTime(p.closed_at),fmt(p.close))+
        (['held','retest'].includes(p.state)?line('回测位',level):line('下一根参考区间',fmt(p.lower)+' – '+fmt(p.upper)))+
        line('区间突破',breakout)+
        line((p.break_at?'突破':'最新')+'成交额 / 前 8 根均值',fmt(p.volume_ratio)+' 倍 · '+(p.volume_ok?'达标':'不足'))+
        line('回测确认',result);
    } else {
      rows=line('15 分钟收盘',p.state==='incomplete'?'分钟数据不完整，等待补齐':'行情暂不可用');
    }
    return '<div class="option-plan '+(check?(up?'':'down'):'wait')+'"><h3>操作参考 · '+title+'</h3>'+
      '<p>'+message+'</p><div class="option-checks">'+rows+
      line('Deribit Gamma',gammaCheck)+'</div></div>';
  }

  const historyPanels = new Map();
  const historyTime = new Intl.DateTimeFormat('zh-CN', {
    timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false
  });
  const actionLabel = action => ({
    long:'<b class="gex-pos">看多</b>', short:'<b class="gex-neg">看空</b>', wait:'<b class="options-zero">观望</b>'
  })[action] || '—';

  function changeReason(e) {
    const reasons = {
      confirmed:e.action==='long'?'放量上破，回踩企稳':'放量下破，反抽受阻',
      incomplete:'行情或期权数据不完整', delivery:'进入交割窗口', near_flip:'进入 Flip 缓冲区',
      gex:'净 GEX 尚未连续确认', deribit:e.deribit==='divergent'?'两平台 Gamma 方向分歧':'等待有效 Deribit Gamma',
      candles:'15 分钟行情不完整', range:'等待放量突破', timeout:'回测确认超时', weak:'突破成交额不足',
      failed:'收盘回到突破位另一侧', reversed:'标记价触及或越过失效位', expired:'突破过期或跨越交割',
      mark:'等待标记价更新', retest:'等待回测确认', barrier:'收盘价与标记价未同时通过关键位'
    };
    return reasons[e.state] || '等待确认';
  }

  function historyPanel(asset) {
    if (historyPanels.has(asset)) return historyPanels.get(asset);
    const panel=document.createElement('section'), id='changes-'+asset;
    panel.className='option-history';
    panel.innerHTML='<div class="option-line"><h3>状态变化历史 · 24 小时</h3>'+
      '<button type="button" aria-expanded="false" aria-controls="'+id+'" hidden></button></div>'+
      '<p class="muted" role="status">正在读取分钟记录…</p><ol id="'+id+'"></ol>';
    const button=panel.querySelector('button');
    button.onclick=()=>{
      const open=panel.classList.toggle('expanded');
      button.setAttribute('aria-expanded',String(open));
      button.textContent=open?'收起':'展开全部';
      panel.querySelector('ol').scrollTop=0;
    };
    historyPanels.set(asset,panel);
    return panel;
  }

  async function loadChanges(asset, now, requestID) {
    const panel=historyPanel(asset), list=panel.querySelector('ol'), button=panel.querySelector('button');
    const status=panel.querySelector('p');
    const query=new URLSearchParams({symbol:asset+'USDT',view:'changes',
      from:new Date(now-86400000).toISOString(),to:new Date(now).toISOString()});
    try {
      const response=await fetch(base+'api/v1/options/history?'+query,
        {cache:'no-store',signal:AbortSignal.timeout(15000)});
      if (!response.ok) throw new Error();
      const {data}=await response.json();
      if (requestID!==sequence) return;
      let count=0, gaps=0;
      const rows=data.events.reverse().map(e=>{
        if (e.previous) count++;
        if (e.gap_minutes) gaps++;
        const prior=e.previous?actionLabel(e.previous)+' → ':e.gap_minutes?'恢复采集 · ':'初始状态 · ';
        const reason=(e.gap_minutes?'缺失 '+Number(e.gap_minutes)+' 分钟，':'')+changeReason(e);
        return '<li><time title="'+stamp(e.evaluated_at)+'">'+
          historyTime.format(new Date(e.evaluated_at))+'</time><span>'+prior+actionLabel(e.action)+
          '</span><span class="muted">'+escape(reason)+'</span></li>';
      }).join('');
      if (list.innerHTML!==rows) list.innerHTML=rows;
      button.hidden=data.events.length<=5;
      button.textContent=panel.classList.contains('expanded')?'收起':'展开全部';
      const unchanged={long:'持续看多',short:'持续看空',wait:'持续观望'}[data.last_action];
      const summary=count?count+' 次变化':gaps?'连续采样期间无变化':unchanged?'期间无变化 · '+unchanged:'期间无变化';
      status.textContent=!data.last_at?'暂无记录':summary+
        (gaps?' · '+gaps+' 处采集中断':'')+' · 北京时间 '+historyTime.format(new Date(data.first_at))+' 至 '+
        historyTime.format(new Date(data.last_at))+(now-Date.parse(data.last_at)>120000?' · 记录延迟':'');
    } catch {
      if (requestID!==sequence) return;
      list.replaceChildren();
      button.hidden=true;
      status.textContent='历史加载失败，下次刷新将自动重试。';
    }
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
    const focused=document.activeElement;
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
        plan(i,line)+'</article>';
    }).join('');
    for (const asset of ['ETH','BTC']) {
      const panel=historyPanel(asset);
      $('options-'+asset.toLowerCase()).append(panel);
      if (panel.contains(focused)) focused.focus({preventScroll:true});
      loadChanges(asset,now,sequence);
    }
    const alert=$('options-alert'), message=alerts.join('　｜　');
    if (message!==alert.textContent) alert.textContent=message;
    alert.hidden=!message;
  }

  const fortnight=14*24;

  // The chart marks the sampling slot. Trades must wait until the signal
  // could have been known, even when the sampled minute already has a price.
  function renderReplay({btc,prices,crossings,from,to,hours}, rawBTC) {
    const enabled=hours===fortnight;
    $('options-fortnight').setAttribute('aria-pressed',String(enabled));
    $('options-replay').hidden=!enabled;
    if (!enabled) return;
    const points=new Map(rawBTC.points.map(p=>[Date.parse(p.time),p]));
    const books=[null,'反向 Top 80','旧口径（含 USDC）'].map(label=>({
      label, samples:0, up:0, down:0, wins:0, closed:0, equity:1, peak:1, draw:0, interrupted:0, missing:0
    }));
    let position=null, next=0;
    const interrupt=()=>{
      if (position) position.book.interrupted++;
      position=null;
    };
    const cutoff=Date.parse(to);
    for (let i=0;i<btc.times.length;i++) {
      if (!continuous(btc,i)) interrupt();
      const at=btc.times[i], book=books[btc.quality[i]];
      if (!book.label) continue;
      book.samples++;
      if (crossings[next]!==at) continue;
      next++;
      const side=Math.sign(btc.values[i]), p=points.get(at);
      if (side>0) book.up++; else book.down++;
      const observed=Date.parse(p.observed_at);
      const available=Math.max(at,Date.parse(p.source_to)||0,observed>0?observed:at+150000);
      const fill=minuteOf(available)+60000;
      if (fill>cutoff) continue;
      const price=openAt(prices,fill);
      if (price===null) {
        book.missing++;
        interrupt();
        continue;
      }
      if (position && fill<=position.fill) interrupt();
      if (position) {
        const ratio=price/position.price;
        const net=position.side*(ratio-1)-(1+ratio)*.0007;
        book.closed++;
        if (net>0) book.wins++;
        book.equity*=Math.max(0,1+net);
        book.peak=Math.max(book.peak,book.equity);
        book.draw=Math.max(book.draw,1-book.equity/book.peak);
      }
      position={book,side,price,fill};
    }
    const total=books[1].samples+books[2].samples;
    const span=btc.times.length?when(btc.times[0])+' 至 '+when(btc.times.at(-1)):'无';
    $('options-coverage').textContent='查询 '+when(from)+' 至 '+when(to)+' · BTC 实测起止 '+span+
      ' · 有效 '+total+' / '+(fortnight*60)+' 分钟'+(total<fortnight*60?'（覆盖不完整）':'');
    $('options-replay-rows').innerHTML=books.filter(b=>b.samples).map(b=>
      '<tr><td>'+b.label+' · '+b.samples+' 点</td><td>'+b.up+' / '+b.down+'</td><td>'+b.wins+' / '+b.closed+
      '</td><td>'+(b.closed?fmt(b.wins*100/b.closed)+'%':'—')+'</td><td>'+(b.closed?paperReturn((b.equity-1)*100):'—')+
      '</td><td>'+(b.closed?fmt(b.draw*100)+'%':'—')+'</td><td>'+b.interrupted+' / '+b.missing+'</td></tr>'
    ).join('') || '<tr><td colspan="7">暂无可回测的 BTC Gamma 数据</td></tr>';
  }

  function render({btc_opens=[], ...raw}, since) {
    const series = raw.series.map(s => chartSeries(s, since && latest.data.series.find(old=>old.symbol===s.symbol), Date.parse(raw.from), since));
    const measured = series.reduce((sum,s)=>sum+s.times.length,0);
    const prices=chartSeries({points:btc_opens},since && latest.data.prices,Date.parse(raw.from),since,true);
    const btc=series.find(s=>s.symbol==='BTCUSDT');
    const data = {...raw,series,measured,btc,prices,crossings:findCrossings(btc)};
    renderReplay(data,raw.series.find(s=>s.symbol==='BTCUSDT'));
    latest={data};
    showInsights(data);
    if (Number.isFinite(data.refresh_seconds)&&data.refresh_seconds>0) cadenceSeconds=data.refresh_seconds;
    scheduleRefresh();
    $('options-method').textContent=data.method;
    $('options-status').textContent='已加载 '+measured+' 个点 · '+cadence(data.refresh_seconds);
    $('options-window').textContent='已加载窗口 '+data.hours+' 小时 · 分钟数据保留 '+data.retention_days+' 天 · 查询截止 '+when(data.to)+' · 历史起始 '+when(data.available_from);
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

  const paperReturn = n => valid(n) ? '<b class="'+tone(n)+'">'+signed(n)+'%</b>' : '—';
  const paperSide = side => side==='long' ? '<b class="buy">多</b>' : '<b class="sell">空</b>';
  const paperName = row => '<strong>'+escape(row.symbol)+'</strong><small>'+(row.source==='deribit'?'Deribit Gamma':'币安净 GEX')+'</small>';
  function renderPaper(report) {
    const rows=report.results;
    $('paper-time').textContent='365 天回测 · 更新于 '+when(report.to);
    const warnings=[];
    if (rows.some(r=>!r.first || Date.parse(r.first)-Date.parse(report.from)>900000))
      warnings.push('历史不足一年，仅统计现有实测区间。');
    if (rows.some(r=>r.closed<20)) warnings.push('部分组少于 20 笔平仓，胜率可能大幅波动。');
    if (Date.now()-Date.parse(report.to)>180000) warnings.push('回放更新延迟，请核对时间。');
    $('paper-notice').textContent=warnings.join(' ');
    $('paper-rows').innerHTML=rows.map(r=>{
      const win=valid(r.win_pct)?'<strong>'+fmt(r.win_pct)+'%</strong><i style="width:'+Math.min(100,Math.max(0,r.win_pct))+'%"></i>':'—';
      const open=r.open?paperSide(r.open.side)+' '+fmt(r.open.price)+'<small>'+stamp(r.open.filled)+'</small>':'空仓';
      return '<tr><td>'+paperName(r)+'</td><td class="paper-win">'+win+'</td><td>'+escape(r.wins)+' / '+escape(r.closed)+'</td><td>'+paperReturn(r.net_pct)+'</td><td>'+
        (valid(r.drawdown_pct)?fmt(r.drawdown_pct)+'%':'—')+'</td><td>'+open+'</td><td>'+stamp(r.first)+'<small>至 '+stamp(r.last)+' · '+escape(r.samples)+' 点</small></td><td>'+escape(r.interrupted)+' / '+escape(r.missing_price)+'</td></tr>';
    }).join('');
    $('paper-trades').innerHTML=rows.flatMap(r=>r.trades.map(t=>({r,t}))).sort((a,b)=>Date.parse(b.t.exit_time)-Date.parse(a.t.exit_time)).map(({r,t})=>
      '<tr><td>'+paperName(r)+'</td><td>'+paperSide(t.entry.side)+'</td><td>'+stamp(t.entry.filled)+'</td><td>'+fmt(t.entry.price)+'</td><td>'+stamp(t.exit_time)+'</td><td>'+fmt(t.exit_price)+'</td><td>'+paperReturn(t.net_pct)+'</td></tr>'
    ).join('') || '<tr><td colspan="7">尚无已平仓交易</td></tr>';
  }
  let paperRequest;
  async function loadPaper() {
    paperRequest?.abort();
    const request=paperRequest=new AbortController();
    try {
      const response=await fetch(base+'api/v1/options/gamma-cross',{signal:request.signal,cache:'no-store',credentials:'same-origin'});
      if (response.status===202) {
        $('paper-time').textContent='正在构建回测，稍后自动刷新';
        return;
      }
      if (!response.ok) throw new Error();
      const report=await response.json();
      if (!request.signal.aborted) renderPaper(report);
    } catch {
      if (!request.signal.aborted) {
        $('paper-time').textContent='回测暂不可用，下次刷新将重试';
        $('paper-rows').replaceChildren();
        $('paper-trades').replaceChildren();
        $('paper-notice').textContent='';
      }
    }
  }

  async function load(automatic=false) {
    if (!$('options-filters').reportValidity()) return;
    loadPaper();
    controller?.abort(); controller=new AbortController();
    const current=++sequence;
    const signal=controller.signal;
    $('options-refresh').setAttribute('aria-busy','true');
    $('options-status').textContent='正在读取 Deribit Gamma…';
    try {
      const hours = Number($('options-hours').value);
      if (hours===fortnight) $('options-fortnight').setAttribute('aria-busy','true');
      const params = new URLSearchParams({hours,btc_price:1});
      let since = null;
      // The 14-day replay needs full completion timestamps for simulated fills.
      if (hours > fortnight) {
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
        $('options-fortnight').removeAttribute('aria-busy');
        $('options-today').removeAttribute('aria-busy');
      }
    }
  }

  $('options-filters').addEventListener('submit',event=>{event.preventDefault();load();});
  function rollingWindow() {
    $('options-today').setAttribute('aria-pressed','false');
    load();
  }
  function loadFortnight() {
    $('options-hours').value=fortnight;
    if (chartView) chartView.interacted=false;
    rollingWindow();
  }
  $('options-fortnight').addEventListener('click',loadFortnight);
  $('options-today').addEventListener('click',()=>{
    const today=$('options-today');
    today.setAttribute('aria-pressed',String(today.getAttribute('aria-pressed')!=='true'));
    $('options-hours').value=24;
    if (latest?.data.hours===24 && !controller) draw(latest.data);
    else {
      today.setAttribute('aria-busy','true');
      load();
    }
  });
  $('options-hours').addEventListener('change',rollingWindow);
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
    if (px<chartPlot.left || px>chartPlot.right) {tooltip.hidden=true;gex?.hover(null);return;}
    const at=chartView.start+(px-chartPlot.left)/(chartPlot.right-chartPlot.left)*(chartView.end-chartView.start);
    gex?.hover(at);
    showDeribit(at);
  });
  function showDeribit(at) {
    const tooltip=$('options-tooltip');
    if (at==null || !latest || !chartView || !chartPlot) {tooltip.hidden=true;return;}
    const rect=$('options-chart').getBoundingClientRect();
    const px=chartPlot.left+(at-chartView.start)/(chartView.end-chartView.start)*(chartPlot.right-chartPlot.left);
    const nearby=[];
    let priceTime=Math.round(at/60000)*60000;
    for (const {symbol,times,values} of latest.data.series) {
      if (hiddenSymbols.has(symbol)) continue;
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
        if (Math.abs(at-times[i])>sampleStep()/2) continue;
        let label='';
        if (symbol==='BTCUSDT') {
          priceTime=times[i];
          const events=latest.data.crossings;
          if (events[lowerBound(events,priceTime)]===priceTime) label=values[i]>0?' ▲ 上穿':' ▼ 下穿';
        }
        nearby.push(symbol+' '+gamma(values[i])+label+' · '+when(times[i]));
      }
    }
    const price=openAt(latest.data.prices,priceTime);
    if (price!==null || nearby.length) nearby.push('BTC 永续 '+(price===null?'缺价':fmt(price)+' USDT')+' · '+when(minuteOf(priceTime)));
    if (!nearby.length) {tooltip.hidden=true;return;}
    tooltip.textContent=nearby.join('\n');
    tooltip.hidden=false; tooltip.style.left=Math.max(8,Math.min(rect.width-tooltip.offsetWidth-8,px+12))+'px'; tooltip.style.top='12px';
  }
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
  $('options-chart').addEventListener('pointerleave',()=>{if(!drag){$('options-tooltip').hidden=true;gex?.hover(null);}});
  const repaint=()=>{if(latest)draw(latest.data);};
  $('options-crossings').addEventListener('toggle',repaint);
  for (const button of document.querySelectorAll('.options-legend button[data-symbol]')) {
    button.addEventListener('click', () => {
      const symbol = button.dataset.symbol;
      if (hiddenSymbols.has(symbol)) hiddenSymbols.delete(symbol);
      else hiddenSymbols.add(symbol);
      button.setAttribute('aria-pressed', String(!hiddenSymbols.has(symbol)));
      repaint();
    });
  }
  window.addEventListener('resize',repaint); window.addEventListener('themechange',repaint);
  document.addEventListener('visibilitychange',()=>{
    if (!document.hidden && !controller && (!latest || Date.now()-Date.parse(latest.data.to)>cadenceSeconds*1000)) load(true);
  });
  scheduleRefresh();
  const gex=window.setupBinanceGEX?.({
    base, showDeribit, getView:()=>chartView,
    setHours:hours=>{$('options-hours').value=hours;rollingWindow();},
    setView:view=>{if(chartView && latest){Object.assign(chartView,view);repaint();}}
  });
  if (new URLSearchParams(location.search).get('hours')===String(fortnight)) loadFortnight();
  else load();
})();

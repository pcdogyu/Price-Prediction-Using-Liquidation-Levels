'use strict';
window.setupBinanceGEX = function({base, showDeribit, getView, setHours, setView}) {
  const $ = id => document.getElementById(id);
  const root=$('gex'), link=$('gex-linked'), hours=$('gex-hours'), status=$('gex-status');
  const canvases=[$('gex-top'),$('gex-bottom')], upper=$('options-chart');
  const minute=60000, periods={'1m':1,'5m':5,'15m':15,'30m':30,'1h':60};
  const symbols=['BTCUSDT','ETHUSDT'];
  const options={metric:'oi',sign:'taker',period:'5m',layout:'split',symbol:symbols[0]};
  const step=()=>periods[options.period]*minute;
  const zone={timeZone:'Asia/Shanghai',hour12:false};
  const clock=new Intl.DateTimeFormat('zh-CN',{...zone,hour:'2-digit',minute:'2-digit'});
  const date=new Intl.DateTimeFormat('zh-CN',{...zone,month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit'});
  const money=new Intl.NumberFormat('zh-CN',{maximumFractionDigits:2,signDisplay:'exceptZero'});
  const compact=new Intl.NumberFormat('zh-CN',{notation:'compact',maximumFractionDigits:1});
  const usd=n=>Math.abs(n)>0 && Math.abs(n)<.01?(n>0?'+':'−')+'<0.01':money.format(n);
  const color=name=>getComputedStyle(root).getPropertyValue('--'+name).trim();
  const following=()=>link.checked && !!getView();
  let view, cache, request, timer, drag, cursor, disabled=false;
  const hairs=new Map();
  for(const canvas of [upper,...canvases]){
    const hair=document.createElement('div');
    hair.className='gex-hair';hair.hidden=true;
    canvas.parentElement.append(hair);hairs.set(canvas,hair);
  }
  function group(key,items){
    const node=$('gex-'+key);
    for (const [value,title] of Object.entries(items)){
      const btn=document.createElement('button');
      btn.type='button';btn.value=value;btn.textContent=title;
      btn.setAttribute('aria-pressed',String(options[key]===value));
      btn.addEventListener('click',()=>{
        if(options[key]===value)return;
        options[key]=value;
        for(const b of node.children)b.setAttribute('aria-pressed',String(b===btn));
        update();
      });
      node.append(btn);
    }
  }
  group('metric',{oi:'持仓 GEX',trade:'成交 GEX',net:'整体变化'});
  group('sign',{taker:'主动买卖',call_put:'Call / Put'});
  group('period',Object.fromEntries(Object.keys(periods).map(k=>[k,k])));
  group('symbol',{BTCUSDT:'BTC',ETHUSDT:'ETH'});

  function key(){
    return [options.metric,options.sign,options.period].join('/');
  }
  function update(){
    root.dataset.layout=options.layout;
    $('gex-sign').hidden=options.metric!=='trade';
    $('gex-symbol').hidden=options.layout!=='one';
    canvases[1].parentElement.hidden=options.layout!=='split';
    $('gex-method').textContent={
      oi:'按上期 Gamma 和指数价计算持仓增减贡献，Call 为正、Put 为负。新合约先建立基线，到期退出单独标记。',
      net:'本期净 GEX 减去上期净 GEX，包含持仓、行情重估及到期影响。净值上升时仍可能为负。',
      trade: (options.sign==='taker'?'主动买入为正，主动卖出为负。':'Call 主动买入为正、卖出为负，Put 方向相反。')+'按成交时 Gamma 加权，排除大宗成交。'
    }[options.metric]+(options.layout==='pair'?' 同图每组左侧为 BTC，右侧斜纹为 ETH。':'');
    render();
    schedule();
  }

  function schedule(force=false){
    clearTimeout(timer);
    if(!view || disabled)return;
    const start=Math.floor(view.start),end=Math.ceil(view.end);
    if(!force && cache?.key===key() && start>=cache.from && end<=cache.to && Date.now()-cache.loaded<60000){
      describe();return;
    }
    if(request && (request.key!==key() || start<request.from || end>request.to))request.abort();
    timer=setTimeout(()=>load(force),force?0:150);
  }

  // A rolling window only needs the open period and a short overlap.
  // Preserve the last complete result until all pages of a replacement arrive.
  async function load(force){
    if(disabled)return;
    request?.abort();
    const active=new AbortController(),k=key(),size=step();
    const from=Math.floor(view.start),to=Math.ceil(view.end);
    request=Object.assign(active,{key:k,from,to});
    const overlap=Math.max(size*2,5*minute);
    const incremental=cache?.key===k && from>=cache.from && to>=cache.to &&
      from<cache.to && to-cache.to<=overlap && (!force || to>=Date.now()-overlap);
    let cursorMS=incremental?Math.max(from, Math.floor((cache.to-overlap)/size)*size):from;
    const series=new Map(symbols.map(s=>[s,{points:new Map()}]));
    if(incremental)for(const [s,prev] of cache.series){
      for(const [ts,p] of prev.points)if(ts+size>from && ts<cursorMS)series.get(s).points.set(ts,p);
    }
    status.textContent='正在读取币安 GEX…';
    $('gex-refresh').setAttribute('aria-busy','true');
    const timeout=setTimeout(()=>active.abort('timeout'),90000);
    try{
      do {
        const params=new URLSearchParams({from_ms:cursorMS,to_ms:to,metric:options.metric,sign:options.sign,interval:options.period});
        const response=await fetch(base+'api/v1/options/binance-gex?'+params,{cache:'no-store',signal:active.signal});
        if(!response.ok)throw Error('GEX');
        const packet=await response.json();
        if(request!==active || active.signal.aborted)return;
        if(packet.disabled){disabled=true;root.hidden=true;return;}
        const data=packet.data;
        for(const row of data.series){
          const dest=series.get(row.symbol);
          dest.last=row.latest_ms;
          for(const p of row.points)dest.points.set(p.start_ms,p);
        }
        if(!data.next_ms)break;
        if(data.next_ms<=cursorMS)throw Error('invalid cursor');
        cursorMS=data.next_ms;
      }while(cursorMS<to);
      cache={key:k,series,from,to,loaded:Date.now()};
      render();describe();
    }catch(e){
      if(request===active && (!active.signal.aborted || active.signal.reason==='timeout')){
        status.textContent='更新失败，请重试'+(cache?.key===k?' · 保留 '+date.format(cache.loaded)+' 的结果':'');
      }
    }finally{
      clearTimeout(timeout);
      if(request===active){request=null;$('gex-refresh').removeAttribute('aria-busy');}
    }
  }

  function describe(){
    if(cache?.key!==key())return;
    const latest=[...cache.series.values()].map(s=>s.last).filter(Boolean);
    const stale=latest.some(t=>Date.now()-t>4*minute);
    status.textContent=!latest.length?'等待首次采集 · 分钟历史自启用起累计':
      (stale?'数据延迟 · ':'')+'最近结算 '+date.format(Math.max(...latest)+minute)+' · 每分钟更新';
  }
  function seriesFor(canvas){
    return options.layout==='split'?[symbols[canvases.indexOf(canvas)]]:options.layout==='one'?[options.symbol]:symbols;
  }
  function axes(canvas){
    const w=canvas.clientWidth,h=canvas.clientHeight,l=w<500?48:66,r=w-18;
    const x=at=>l+(at-view.start)/(view.end-view.start)*(r-l);
    return {w,h,l,r,x};
  }
  function visible(sym){
    if(cache?.key!==key())return [];
    const points=cache.series.get(sym).points,out=[];
    for(let t=Math.floor(view.start/step())*step();t<view.end;t+=step()){
      const p=points.get(t);
      if(p)out.push(p);
    }
    return out;
  }
  function plot(canvas){
    const {w,h,l,r,x}=axes(canvas);
    if(w<=l+18)return;
    const dpr=devicePixelRatio||1;
    canvas.width=Math.round(w*dpr);canvas.height=Math.round(h*dpr);
    const ctx=canvas.getContext('2d');
    ctx.scale(dpr,dpr);
    const names=seriesFor(canvas),sets=names.map(visible);
    const range=view.end-view.start,mid=(h-10)/2,half=mid-34;
    const col=(r-l)*step()/range,slot=col/names.length;
    let max=0,count=0,gaps=0,reason='';
    for(const points of sets)for(const p of points){
      if(Number.isFinite(p.value)){max=Math.max(max,Math.abs(p.value));count++;}
      if(p.state==='gap'){gaps++;reason=p.reason;}
    }
    const peak=max?max*1.08:1;
    const line=(x1,y1,x2,y2,stroke)=>{
      ctx.strokeStyle=stroke;ctx.beginPath();ctx.moveTo(x1,y1);ctx.lineTo(x2,y2);ctx.stroke();
    };
    const muted=color('muted'),grid=color('chart-grid')||color('line'),pos=color('buy'),neg=color('sell');
    ctx.font='11px system-ui';
    ctx.fillStyle=muted;
    for(const n of [-1,-.5,0,.5,1]){
      const y=mid-n*half;
      line(l,y,r,y,n===0?color('options-zero'):grid);
      ctx.fillText(compact.format(peak*n),4,y+4,l-6);
    }
    const ticks=w<500?3:7;
    for(let i=0;i<ticks;i++){
      const t=view.start+range*i/(ticks-1),px=x(t);
      line(px,34,px,h-40,grid);
      const label=(range>86400000?date:clock).format(t);
      const width=ctx.measureText(label).width;
      ctx.fillText(label,Math.max(l,Math.min(r-width,px-width/2)),h-12);
    }
    ctx.save();ctx.beginPath();ctx.rect(l,30,r-l,h-62);ctx.clip();
    sets.forEach((points,j)=>{
      const drawn=new Map();
      for(const p of points){
        const left=x(p.start_ms)+j*slot;
        if(!Number.isFinite(p.value)){
          if(p.state==='gap'){ctx.fillStyle=muted;ctx.fillRect(left,h-36,Math.max(1,slot-1),2);}
          continue;
        }
        const value=p.value,dir=Math.sign(value);
        // At subpixel density keep both extremes, never sum across bins.
        const px=slot<1?Math.floor(left):left+slot*.08;
        const id=px*3+dir;
        if(slot<1 && (drawn.get(id)??-1)>=Math.abs(value))continue;
        if(slot<1)drawn.set(id,Math.abs(value));
        const width=Math.max(1,slot*.84),height=Math.max(1,Math.abs(value)/peak*half);
        const y=dir>0?mid-height:mid;
        ctx.globalAlpha=p.state==='building'?.55:1;
        ctx.fillStyle=dir>0?pos:dir<0?neg:muted;
        ctx.fillRect(px,y,width,height);
        if(j===1 && width>=3){
          ctx.save();ctx.beginPath();ctx.rect(px,y,width,height);ctx.clip();
          for(let i=0;i<width+height;i+=5)line(px+i,y,px+i-height,y+height,color('chart-bg'));
          ctx.restore();
        }
        ctx.globalAlpha=1;
      }
    });
    ctx.restore();
    const title=names.map((s,i)=>{
      const p=sets[i].findLast(v=>v.state!=='pending');
      return s.slice(0,3)+(p && Number.isFinite(p.value)?' '+usd(p.value)+(p.state==='building'?' 进行中':''):' —');
    }).join('    ');
    ctx.font='600 12px system-ui';ctx.fillStyle=color('text');ctx.fillText(title,10,21,w-20);
    ctx.fillStyle=muted;ctx.font='12px system-ui';
    const hint=!count?(reason?(reason+(step()>minute?' · 可切换至 1m 查看已采集分钟':'')):'当前区间暂无有效数据'):slot<1?'密集区显示极值，放大查看':gaps?'底部短线标记缺数':'';
    if(hint)ctx.fillText(hint,l+8,51,r-l-12);
    canvas.dataset.rangeStart=new Date(view.start).toISOString();
    canvas.dataset.rangeEnd=new Date(view.end).toISOString();
    canvas.dataset.points=count;
    canvas.setAttribute('aria-label',title+' · '+options.period+' · '+hint);
  }

  function showHair(canvas,t){
    const hair=hairs.get(canvas),{x}=axes(canvas);
    hair.hidden=t==null;
    if(t!=null)hair.style.left=x(t)+'px';
  }
  function cross(t,fromUpper=false){
    if(!view || disabled || (fromUpper && !following()))return;
    cursor=t;
    if(following()){
      showHair(upper,t);
      if(!fromUpper)showDeribit(t);
    }
    for(const c of canvases){
      if(c.parentElement.hidden)continue;
      const tip=c.parentElement.querySelector('.options-tooltip');
      showHair(c,t);
      tip.hidden=t==null;
      if(t==null)continue;
      const at=Math.floor(t/step())*step();
      const lines=[date.format(at)+' – '+clock.format(at+step())+' · '+options.period];
      for(const s of seriesFor(c)){
        const p=cache?.key===key()?cache.series.get(s).points.get(at):null;
        let detail='无数据';
        if(p){
          detail=Number.isFinite(p.value)?usd(p.value)+' 美元':p.reason;
          if(p.state!=='ok')detail+=(p.state==='building'?' · 进行中':'')+' · '+p.valid+'/'+p.expected+' 分钟';
          if(p.expired || p.listed)detail+=' · 到期 '+(p.expired||0)+' / 新增 '+(p.listed||0);
          if(options.metric==='trade')detail+=' · 成交 '+(p.trades||0)+' 笔';
          if(p.blocks)detail+=' · 排除大宗 '+p.blocks+' 笔';
        }
        lines.push(s+'  '+detail);
      }
      tip.textContent=lines.join('\n');
      const {w,x}=axes(c);
      tip.style.left=Math.max(6,Math.min(w-tip.offsetWidth-6,x(t)+12))+'px';
      tip.style.top='32px';
    }
  }
  function render(){
    if(!view || disabled)return;
    cross(null);
    for(const c of canvases)if(!c.parentElement.hidden)plot(c);
  }
  function sync(v){
    if(!link.checked || disabled)return;
    view={...v};hours.value=v.hours;
    render();schedule();
  }
  function change(v){
    if(following()){setView(v);return;}
    const span=Math.min(v.baseEnd-v.baseStart,Math.max(3600000,v.end-v.start));
    const start=Math.min(v.baseEnd-span,Math.max(v.baseStart,v.start));
    view={...v,start,end:start+span};
    render();schedule();
  }
  function reset(){
    change({...view,start:view.baseStart,end:view.baseEnd,interacted:false});
  }
  function zoom(ratio,factor){
    const anchor=view.start+(view.end-view.start)*ratio;
    const span=Math.min(view.baseEnd-view.baseStart,Math.max(3600000,(view.end-view.start)*factor));
    change({...view,start:anchor-span*ratio,end:anchor+span*(1-ratio),interacted:true});
  }
  for(const c of canvases){
    const ratio=e=>{const {l,r}=axes(c);return (e.clientX-c.getBoundingClientRect().left-l)/(r-l);};
    c.addEventListener('wheel',e=>{
      const x=ratio(e);if(x<0 || x>1)return;
      e.preventDefault();zoom(x,e.deltaY>0?1.25:.8);
    },{passive:false});
    c.addEventListener('dblclick',reset);
    c.addEventListener('pointerdown',e=>{
      if(e.button!==0)return;
      drag={v:{...view},x:ratio(e),id:e.pointerId};c.setPointerCapture(e.pointerId);
    });
    c.addEventListener('pointermove',e=>{
      const x=ratio(e);
      if(drag && drag.id===e.pointerId){
        const v=drag.v,d=(drag.x-x)*(v.end-v.start);
        change({...v,start:v.start+d,end:v.end+d,interacted:true});
      }else cross(x<0||x>1?null:view.start+x*(view.end-view.start));
    });
    c.addEventListener('lostpointercapture',()=>{drag=null;});
    c.addEventListener('pointerleave',()=>cross(null));
    c.addEventListener('blur',()=>cross(null));
    c.addEventListener('keydown',e=>{
      if(e.key==='Home')reset();
      else if(['+','=','-'].includes(e.key))zoom(.5,e.key==='-'?1.25:.8);
      else if(['ArrowLeft','ArrowRight'].includes(e.key)){
        const t=cursor??(e.key==='ArrowLeft'?view.end-1+step():view.start-step());
        cross(Math.max(view.start,Math.min(view.end-1,t+(e.key==='ArrowLeft'?-1:1)*step())));
      }else return;
      e.preventDefault();
    });
  }

  function ownWindow(force){
    const end=Date.now(),start=end-Number(hours.value)*3600000;
    if(force || !view?.interacted)view={baseStart:start,baseEnd:end,start,end,hours:Number(hours.value),interacted:false};
    render();schedule(true);
  }
  link.addEventListener('change',()=>{
    hairs.get(upper).hidden=true;showDeribit(null);
    if(following())sync(getView());else render();
  });
  hours.addEventListener('change',()=>{
    if(!hours.reportValidity())return;
    if(link.checked)setHours(hours.value);else ownWindow(true);
  });
  $('gex-layout').addEventListener('change',e=>{options.layout=e.target.value;update();});
  $('gex-refresh').addEventListener('click',()=>{if(!following())ownWindow(false);else schedule(true);});
  window.addEventListener('resize',render);
  window.addEventListener('themechange',render);
  const refresh=()=>{if(!document.hidden && !disabled && !request){if(!following())ownWindow(false);else schedule(true);}};
  setInterval(refresh,60000);
  document.addEventListener('visibilitychange',refresh);
  ownWindow(true);update();
  return {sync,hover:t=>cross(t,true)};
};

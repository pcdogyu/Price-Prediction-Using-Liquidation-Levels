'use strict';
(async () => {
  const $ = id => document.getElementById(id);
  const base = document.querySelector('meta[name="app-base"]').content;
  const date = ms => new Date(ms+28800000).toISOString().slice(0,16).replace('T',' ');
  const stamp = ms => date(ms).slice(5);
  const fmt = (v,d=2) => Number.isFinite(v) ? v.toFixed(d) : '—';
  const signed = (v,d=2) => (v>0?'+':'')+fmt(v,d);
  const pct = v => Number.isFinite(v) ? fmt(v)+'%' : '—';
  const pp = v => Number.isFinite(v) ? signed(v)+' 个百分点' : '—';
  const tone = v => v>0?'pos':v<0?'neg':'';
  const color = (v,text) => '<span class="'+tone(v)+'">'+text+'</span>';
  const ci = (x,unit='%') => x ? fmt(x[0])+' ～ '+fmt(x[1])+unit : '样本不足';
  const period = n => n>=60 ? (n/60)+'h' : n+'m';
  const empty = label => '<div class="empty">'+label+'</div>';
  const cell = (s,k,fn=pct) => s?.N ? fn(s[k]) : '—';
  const table = (cols,rows) => '<table><thead><tr>'+cols.map(c=>'<th scope="col">'+c+'</th>').join('')+'</tr></thead><tbody>'+
    rows.map(row=>'<tr>'+row.map(c=>'<td>'+c+'</td>').join('')+'</tr>').join('')+'</tbody></table>';
  const level = (r,i) => (r.Levels[i-1]??-1)+' ～ '+(r.Levels[i]??1);
  const precisions=['0.025','0.05','0.10','0.20'];
  const state = {modes:'ETH',directions:'BTC',ranges:'24h',precision:'0.05',heatPrecision:'0.05',matrixPrecision:'0.05',
    layout:$('layout').querySelector('[aria-pressed=true]').value,links:{split:true,combined:false}};
  let data, page=0, controller;
  let view=null,drag=null,frame=0;
  const maxDays=365, dayMs=86400000;
  const now=Date.now(), today=date(now).slice(0,10);
  for(const id of ['from','to']){
    $(id).max=today;
    $(id).min=date(now-maxDays*dayMs).slice(0,10);
  }
  $('from').value=date(now-6*dayMs).slice(0,10);
  $('to').value=today;
  const preferencesURL=base+'api/v1/user/gamma-preferences';
  const preferenceError=$('preferenceError');
  $('refresh').disabled=true;
  try{
    const res=await fetch(preferencesURL,{cache:'no-store',signal:AbortSignal.timeout(5000)});
    if(!res.ok)throw Error(res.status);
    const p=await res.json();
    state.modes=p.mode==='dual'?'双币关联':p.mode;
    state.directions=p.direction;
    state.ranges=p.period==='custom'?'自定义':p.period;
    if(p.period==='custom'){
      $('from').value=p.from;
      $('to').value=p.to;
    }
  }catch{
    preferenceError.textContent='无法读取个人设置，暂时显示 ETH 最近 24 小时。';
    preferenceError.hidden=false;
  }finally{
    $('refresh').disabled=false;
  }
  // Serialize writes independently of cancellable report requests.
  let saving=false,pending;
  async function savePreferences(selection){
    pending=selection;
    if(saving)return;
    saving=true;
    while(pending){
      const body=JSON.stringify(pending);
      pending=null;
      try{
        const res=await fetch(preferencesURL,{method:'PUT',headers:{'Content-Type':'application/json'},
          body,keepalive:true,signal:AbortSignal.timeout(8000)});
        if(!res.ok)throw Error(res.status);
        preferenceError.hidden=true;
      }catch{
        preferenceError.textContent='本次选择未能保存，请重新选择品种或周期重试。';
        preferenceError.hidden=false;
      }
    }
    saving=false;
  }
  const selectFilter=button=>load(button,true);
  function controls(id,items,label=x=>x,onChange=selectFilter,title){
    const rail=$(id);
    rail.innerHTML='<span>'+(title||rail.getAttribute('aria-label'))+'</span>';
    for (const x of items){
      const b=document.createElement('button');
      b.type='button';
      b.textContent=label(x);
      b.setAttribute('aria-pressed',x===state[id]);
      b.onclick=()=>{
        state[id]=x;
        rail.querySelectorAll(':scope > button').forEach(v=>v.setAttribute('aria-pressed',b===v));
        onChange(b);
      };
      rail.append(b);
    }
  }
  controls('modes',['BTC','ETH','双币关联']);
  controls('heatPrecision',precisions,undefined,renderHeat,'网格精度');
  controls('matrixPrecision',precisions,undefined,renderMatrix,'网格精度');
  controls('precision',precisions,undefined,renderVolatility);
  $('modes').lastElementChild.before($('layout'));
  const layouts=$('layout').querySelectorAll('button');
  for(const b of layouts){
    b.onclick=()=>{
      state.layout=b.value;
      layouts.forEach(v=>v.setAttribute('aria-pressed',b===v));
      if(data&&!$('report').hidden)priceGamma(data);
    };
  }
  controls('directions',['BTC','ETH'],x=>x+' Gamma → '+(x==='BTC'?'ETH':'BTC')+' 价格');
  const rangeLabels={'14d':'2周','21d':'3周','365d':'1年'};
  controls('ranges',['1h','4h','12h','24h','48h','7d','14d','21d','30d','60d','90d','180d',maxDays+'d','自定义'],
    x=>rangeLabels[x]??x.replace('h','小时').replace('d','天'));
  $('dates').onsubmit=e=>{e.preventDefault();selectFilter(e.submitter)};
  $('refresh').onclick=()=>load($('refresh'));
  async function load(button,save=false){
    $('directions').hidden=state.modes!=='双币关联';
    $('dates').hidden=state.ranges!=='自定义';
    controller?.abort();
    const ctl=controller=new AbortController();
    const dual=state.modes==='双币关联';
    const source=dual?state.directions:state.modes;
    const target=dual?(source==='BTC'?'ETH':'BTC'):source;
    const q=new URLSearchParams({source,target});
    $('report').hidden=true;
    document.querySelectorAll('.gs [aria-busy]').forEach(b=>b.removeAttribute('aria-busy'));
    $('status').className='';
    if(state.ranges==='自定义'){
      const a=$('from').value,b=$('to').value;
      if(!a||!b||a>b||b>today||a<$('from').min||Date.parse(b)-Date.parse(a)>=maxDays*dayMs){
        $('status').textContent='请选择有效的起止日期，含首尾最多 '+maxDays+' 天。';
        $('status').className='bad';
        return;
      }
      q.set('from',a);q.set('to',b);
    }else q.set(state.ranges.endsWith('h')?'hours':'days',state.ranges.slice(0,-1));
    if(save){
      const selection={mode:dual?'dual':state.modes,direction:state.directions,period:state.ranges};
      if(q.has('from'))Object.assign(selection,{period:'custom',from:q.get('from'),to:q.get('to')});
      savePreferences(selection);
    }
    $('status').textContent='正在统计 '+source+' Gamma 与 '+target+' 收益…';
    button.setAttribute('aria-busy','true');
    const timer=setTimeout(()=>ctl.abort(),60000);
    try{
      const res=await fetch(base+'api/v1/gamma-stats?'+q,{cache:'no-store',signal:ctl.signal});
      if(!res.ok)throw Error(res.status);
      const report=await res.json();
      if(ctl!==controller)return;
      view=drag=null;
      data=report;
      $('report').hidden=false;
      render(data);
    }catch(e){
      if(ctl!==controller)return;
      $('report').hidden=true;
      $('status').className='bad';
      $('status').textContent=e.message==='401'?'登录已失效，请重新登录。':'统计加载失败，请检查时间范围或点击刷新重试。';
    }finally{
      clearTimeout(timer);
      if(ctl===controller)button.removeAttribute('aria-busy');
    }
  }

  function heatmap(id,r,columns,groups,initial){
    const el=$(id);
    const rows=groups.map((row,i)=>[level(r,i),...row.map((s,j)=>{
      const strength=Math.min(45,6+Math.abs(s.Up-50)*1.2)*Math.min(1,s.N/10);
      const bg='color-mix(in srgb,var(--'+(s.Up>=50?'buy':'sell')+') '+strength+'%,var(--panel))';
      return '<button type="button" data-row="'+i+'" data-col="'+j+'" aria-pressed="false" '+
        'aria-label="Gamma '+level(r,i)+'，'+columns[j]+'，上涨率 '+cell(s,'Up')+'，'+s.N+' 个样本" '+
        (s.N?'style="background:'+bg+'"':'disabled')+'>'+(s.N?fmt(s.Up,1)+'%<small>n='+s.N+'</small>':'—')+'</button>';
    })]).reverse();
    const compact=id==='matrix'&&columns.length>10;
    const headers=compact?columns.map(x=>x.replace(' ～ ',' ～<br>')):columns;
    el.innerHTML='<div class="scroll map">'+table(['Gamma',...headers],rows)+'</div><div class="detail" aria-live="polite"></div>';
    const detail=el.querySelector('.detail');
    function select(b){
      el.querySelector('[aria-pressed=true]')?.setAttribute('aria-pressed',false);
      b.setAttribute('aria-pressed',true);
      const i=+b.dataset.row,j=+b.dataset.col,s=groups[i][j];
      detail.innerHTML='<b>'+level(r,i)+' · '+columns[j]+'</b>'+[
        ['样本',s.N+' / '+s.Days+' 天'],['上涨',pct(s.Up)],['下跌',pct(s.Down)],['平均收益',pct(s.Mean)],
        ['平均最大涨幅',pct(s.High)],['平均最大跌幅',pct(s.Low)],['平均最大回撤',pct(s.Drawdown)],
        ['上涨率 95% 区间',ci(s.CI)],['基准',pct(s.Baseline)],['提升',pp(s.Lift)],['提升 95% 区间',ci(s.LiftCI,' 个百分点')]
      ].map(([k,v])=>'<div><span>'+k+'</span>'+v+'</div>').join('');
    }
    el.onclick=e=>{const b=e.target.closest('button:enabled');if(b)select(b)};
    const first=el.querySelector('[data-row="'+r.CurrentBin+'"][data-col="'+initial+'"]:enabled')||
      el.querySelector('[data-col="'+initial+'"]:enabled')||el.querySelector('button:enabled');
    if(first)select(first);else detail.textContent='没有满足条件的完整样本。';
    if(id==='matrix'){
      const scroller=el.querySelector('.map');
      scroller.classList.toggle('compact',compact);
      scroller.style.setProperty('--columns',columns.length);
      // Keep the active change interval in view beside the sticky Gamma labels.
      const th=scroller.querySelectorAll('th');
      const active=th[1+(first?Number(first.dataset.col):initial)];
      scroller.scrollLeft=active.offsetLeft+(active.offsetWidth-scroller.clientWidth-th[0].offsetWidth)/2;
    }
  }

  const metric=(label,num,hint,cls='',active=false)=>'<div class="surface metric '+(active?'highlight':'')+'"><span>'+label+'</span><strong class="'+cls+'">'+num+'</strong><small>'+hint+'</small></div>';
  function marketMaker(r){
    const g=r.MarketMaker, net=g?.NetGEXUSD;
    const time=g?.Time?'<time title="'+r.Source+' · '+date(g.Time)+' 北京时间">'+date(g.Time).slice(-5)+'</time>':'';
    const label='做市商指数 · 估算'+time;
    if(g?.State!=='ok'||!Number.isFinite(net)){
      const reason={partial:'合约覆盖不全',stale:'数据已过期'}[g?.State]||'暂无数据';
      return metric(label,'—','币安净 GEX · '+reason);
    }
    const mode=net>0?'高抛低吸':net<0?'追涨杀跌':'中性';
    const amount=Math.abs(net)>=10000?signed(net/10000)+' 万美元':
      net!==0&&Math.abs(net)<.01?(net>0?'+':'')+net.toExponential(2)+' 美元':signed(net)+' 美元';
    const detail=r.Source+' · '+date(g.Time)+' · 净 GEX '+net.toLocaleString('zh-CN',{maximumSignificantDigits:12})+' 美元';
    return metric(label,mode,'币安净 GEX <b title="'+detail+'">'+amount+'</b>',tone(net));
  }

  function sampleCount(n){
    const [tier,hint,range]=!n?['empty-bin','','无']:
      n<10?['small','仅观察','不足 10 个']:n<30?['caution','谨慎参考','10–29 个']:
      n<100?['normal','常规','30–99 个']:['large','重点关注','至少 100 个'];
    return '<span class="vol-count '+tier+'" title="'+range+'样本">'+n+'<small>'+hint+'</small></span>';
  }

  function renderVolatility(){
    const grid=data.Volatility[state.precision];
    const scope=state.precision==='0.20'?'沿用原区间':'±0.2 内细分';
    $('gridNote').textContent=scope+' · 共 '+data.Base.N+' 个样本 · 不足 10 个不着色';
    const cols=['Gamma 区间','样本','平均振幅','平均 RV','振幅 > 0.5%','振幅 > 1%','振幅 > 2%'];
    const rows=grid.Rows.map((v,i)=>({
      label:level(grid,i), n:v.N, values:[v.Range,v.RV,...v.Above]
    })).reverse();
    const eligible=rows.filter(r=>r.n>=10);
    const peaks=cols.slice(2).map((_,j)=>Math.max(0,...eligible.map(r=>r.values[j])));
    const vol=$('vol');
    vol.innerHTML=table(cols,rows.map(({label,n,values})=>[
      label,sampleCount(n),...values.map(x=>n?pct(x):'—')
    ]));
    const body=vol.querySelector('tbody');
    rows.forEach(({n,values},i)=>{
      const row=body.rows[i];
      if(n<10){row.className='vol-small';return}
      values.forEach((x,j)=>{
        if(x>0&&peaks[j])row.cells[j+2].style.setProperty('--intensity',32*x/peaks[j]+'%');
      });
    });
  }

  function renderHeat(){
    const r=data,grid=r.OtherGrids[state.heatPrecision]??r;
    const col=r.Horizons.indexOf(r.Horizon),s=grid.Heat[grid.CurrentBin]?.[col];
    const history=state.ranges==='自定义'&&$('to').value<today;
    const last=history?'期末':'当前';
    $('summary').innerHTML=metric(last+' '+r.Source+' Gamma',signed(r.Current,4),'近 15 分钟变化 '+signed(r.Delta,4),tone(r.Current))+
      '<a class="maker-link" href="'+base+'market-maker?at='+r.To+'#'+r.Source+'" title="查看 '+r.Source+' 做市商详情">'+marketMaker(r)+'</a>'+
      metric(period(r.Horizon)+' 历史上涨概率',cell(s,'Up'),'95% 区间 '+(s?.N?ci(s.CI):'—'),tone(s?.Lift),true)+
      metric('历史平均收益',cell(s,'Mean'),'基准上涨率 '+cell(r.Base,'Up'),tone(s?.Mean))+
      metric('区间样本 / 总样本',(s?.N??'—')+' / '+r.Base.N,'较基准提升 '+pp(s?.Lift));
    $('pair').textContent=grid.CurrentBin<0?'无新鲜 Gamma，暂停区间估计':'摘要对应 Gamma 区间 '+level(grid,grid.CurrentBin);
    heatmap('heat',grid,r.Horizons.map(period),grid.Heat,col);
  }

  function renderMatrix(){
    const r=data,grid=r.OtherGrids[state.matrixPrecision]??r;
    const bounds=grid.Changes;
    const changeNames=bounds.map((v,i)=>i===0?'< '+v:bounds[i-1]+' ～ '+v);
    changeNames.push('≥ '+bounds.at(-1));
    const change=bounds.filter(x=>(r.Delta??0)>=x).length;
    heatmap('matrix',grid,changeNames,grid.Matrix,change);
  }

  function render(r){
    $('status').textContent=date(r.From)+' 至 '+date(r.To)+' · '+r.Source+' Gamma → '+r.Target+' '+period(r.Horizon)+' 收益 · '+
      (r.Count?'有效记录 '+r.Count.toLocaleString()+' 条，最新起点 '+stamp(r.Last)+(r.Current==null?'（已过期）':''):'暂无符合口径的 Gamma 记录')+
      (!r.Base.N?' · 暂无完整收益窗口':'');
    $('coverage').textContent=[
      r.Count?'统计覆盖 '+date(r.First)+' 至 '+date(r.Last):'',
      r.Backfilled?'MM 回补 '+r.Backfilled+' 分钟'+(r.Recomputed?'（含期权链重算 '+r.Recomputed+' 分钟）':''):'',
      r.Estimated?r.Estimated+' 条记录按 150 秒预留采集时延':'',
      r.Interpolated?'Gamma 线性补值 '+r.Interpolated+' 分钟，仅供看图，不计入统计':'',
      r.Removed?'已排除 '+r.Removed+' 条不符合统计口径的记录':''
    ].filter(Boolean).join(' · ');
    $('joint').hidden=!r.Joint;
    if(r.Joint)$('joint').querySelector('.scroll').innerHTML=table([r.Source+' Gamma',r.Target+' Gamma','有效样本',r.Target+' 上涨率','平均收益','基准提升','95% 上涨率区间'],
      r.Joint.map((v,i)=>[i<2?'正':'负',i%2?'负':'正',v.N,cell(v,'Up'),cell(v,'Mean'),pp(v.Lift),ci(v.CI)]));
    renderHeat();
    renderMatrix();
    renderVolatility();
    $('cross').innerHTML='<div class="detail">'+r.Cross.map((v,i)=>'<div><span>'+(i?'下穿':'上穿')+' '+v.N+' 次</span>顺向率 '+cell(v,i?'Down':'Up')+'</div>').join('')+'</div>';
    $('test').innerHTML=table(['事件','样本','上涨率','平均收益','相对基准提升','95% 提升区间（百分点）','探索性判断'],r.Cross.map((v,i)=>{
      const bounds=v.LiftCI;
      const test=!bounds?'样本不足':bounds[0]>0?'显著偏高':bounds[1]<0?'显著偏低':'不显著';
      return [i?'下穿':'上穿',v.N,cell(v,'Up'),cell(v,'Mean'),pp(v.Lift),ci(bounds,''),'<span class="badge">'+test+'</span>'];
    }));
    page=0;events();charts();
  }
  function events(){
    const filter=$('eventFilter').value;
    const rows=(data.Events||[]).filter(e=>filter==='all'||e.Up===(filter==='up')).reverse();
    const count=Math.max(1,Math.ceil(rows.length/12));
    $('events').innerHTML=rows.length?table(['起点（北京时间）','方向','Gamma','开盘价','结束价','收益率','最大涨幅','最大跌幅','可用时间'],
      rows.slice(page*12,page*12+12).map(e=>[date(e.Time),color(e.Up?1:-1,e.Up?'上穿':'下穿'),signed(e.Gamma,4),fmt(e.Entry),fmt(e.Exit),color(e.Return,pct(e.Return)),pct(e.High),pct(e.Low),e.Estimated?'估算':'实测'])):empty('暂无符合条件的穿轴事件');
    $('total').textContent=rows.length+' 次 · '+(page+1)+' / '+count;
    $('prev').disabled=!page;$('next').disabled=page+1>=count;
  }
  $('eventFilter').onchange=()=>{page=0;events()};
  $('prev').onclick=()=>{page--;events()};
  $('next').onclick=()=>{page++;events()};

  // Snap prices to whole USDT. Equal intervals on either side of the
  // midpoint keep the middle grid line aligned with zero on the Gamma axis.
  function priceGrid(low,high){
    const target=Math.max(1,(high-low)/6);
    const unit=10**Math.floor(Math.log10(target));
    const step=[1,2,2.5,5,10].map(n=>n*unit).find(n=>Number.isInteger(n)&&n>=target);
    const mid=Math.round((low+high)/(2*step))*step;
    const half=Math.max(2,Math.ceil(Math.max(mid-low,high-mid)/step));
    return {lo:mid-half*step,hi:mid+half*step,intervals:2*half};
  }

  // Pan and zoom the two plots together in time, including irregularly sampled
  // history. Keep their SVG elements mounted during a gesture for pointer capture.
  function setView(start,span){
    const all=data.Line,first=all[0].Time,last=all.at(-1).Time;
    if(span==null||span>=last-first)view=null;
    else{
      start=Math.max(first,Math.min(start,last-span));
      view={start,end:start+span};
    }
    if(!frame)frame=requestAnimationFrame(()=>{
      frame=0;
      if(!$('report').hidden)priceGamma(data,true);
    });
  }
  function navigate(svg,left,right,hover){
    const width=right-left;
    function zoom(ratio,factor){
      const all=data.Line,first=all[0].Time,full=all.at(-1).Time-first;
      const start=view?.start??first,span=view?view.end-start:full;
      // Keep several samples in view even when the server thinned a long range.
      const minimum=Math.max(5*60000,6*full/(all.length-1));
      const next=Math.min(full,Math.max(minimum,span*factor));
      if(next!==span)setView(start+ratio*(span-next),next);
    }
    svg.onwheel=e=>{
      if(!e.deltaY||e.ctrlKey||e.metaKey||drag)return;
      const ratio=(e.clientX-svg.getBoundingClientRect().left-left)/width;
      if(ratio<0||ratio>1)return;
      e.preventDefault();
      const steps=e.deltaMode?Math.sign(e.deltaY):Math.max(-1,Math.min(1,e.deltaY/100));
      zoom(ratio,1.25**steps);
    };
    svg.ondblclick=()=>{if(view)setView()};
    svg.onpointerdown=e=>{
      if(e.button!==0||!e.isPrimary)return;
      hover(e);
      if(!view)return;
      svg.setPointerCapture(e.pointerId);
      drag={id:e.pointerId,x:e.clientX,start:view.start,span:view.end-view.start};
      svg.classList.add('panning');
    };
    svg.onpointermove=e=>{
      if(!drag){hover(e);return}
      if(drag.id===e.pointerId)setView(drag.start-(e.clientX-drag.x)*drag.span/width,drag.span);
    };
    svg.onpointerup=svg.onpointercancel=svg.onlostpointercapture=e=>{
      if(drag?.id!==e.pointerId)return;
      drag=null;
      svg.classList.remove('panning');
    };
    svg.classList.toggle('zoomed',!!view);
  }

  // The same SVG renderer supports separate units on the right axis,
  // disconnected samples and a keyboard-accessible inspection cursor.
  function plot(id,points,series,opts={}){
    const el=$(id);
    const width=el.clientWidth;
    if(!width)return;
    const hasValues=points?.some(p=>series.some(s=>Number.isFinite(p[s.key])));
    if(!hasValues&&!opts.view){
      el.innerHTML=empty(opts.none||'有效样本不足');return;
    }
    if(!opts.reuse||!el.querySelector('svg')){
      el.innerHTML='<div class="legend">'+series.map(s=>'<span><i style="background:var(--'+s.color+')"></i>'+s.label+'</span>').join('')+(opts.legend||'')+
        '</div><svg tabindex="0" role="img" aria-label="'+series.map(s=>s.label).join('、')+'，可用左右方向键查看"></svg><div hidden class="tip" role="status"></div>';
    }
    const svg=el.querySelector('svg'),tip=el.querySelector('.tip');
    tip.hidden=true;
    const left=opts.dual?55:50,right=width-(opts.dual?49:13),top=14,bottom=svg.clientHeight-30;
    const n=points.length,bar=(right-left)/Math.max(1,n);
    const start=opts.view?.start??points[0]?.Time,end=opts.view?.end??points.at(-1)?.Time;
    const horizontal=i=>opts.bars?left+bar*(i+.5):left+(right-left)*(opts.time&&end>start?(points[i].Time-start)/(end-start):n===1?.5:i/(n-1));
    let content='';
    const line=(x1,y1,x2,y2,c='chart-grid')=>'<line x1="'+x1+'" y1="'+y1+'" x2="'+x2+'" y2="'+y2+'" stroke="var(--'+c+')"/>';
    const label=(x,y,v,a='middle')=>'<text x="'+x+'" y="'+y+'" text-anchor="'+a+'">'+v+'</text>';
    const scales=[];
    let intervals=4;
    for(let axis=0;axis<(opts.dual?2:1);axis++){
      const keys=opts.dual?(axis?series.slice(1):[series[0]]):series;
      const values=points.flatMap(p=>keys.map(s=>p[s.key])).filter(Number.isFinite);
      let lo=values.length?Math.min(...values):0,hi=values.length?Math.max(...values):1;
      if(values.length&&keys[0].grid)({lo,hi,intervals}=keys[0].grid(lo,hi));
      if(opts.symmetricAxis===axis){hi=Math.max(.01,Math.abs(lo),Math.abs(hi));lo=-hi}
      if(lo===hi){const pad=Math.abs(lo)*.001||.01;lo-=pad;hi+=pad}
      const y=v=>bottom-(bottom-top)*(v-lo)/(hi-lo);
      scales.push(y);
      for(let j=0;j<=intervals;j++){
        const v=lo+(hi-lo)*(j/intervals),yy=y(v);
        if(!axis)content+=line(left,yy,right,yy,opts.symmetricAxis!=null&&j===intervals/2?'strong-line':'chart-grid');
        if(values.length)content+=label(axis?right+6:left-6,yy+4,keys[0].tick?.(v)??fmt(v),axis?'start':'end');
      }
    }
    if(!hasValues)content+=label((left+right)/2,(top+bottom)/2,'当前视野暂无数据');
    const tickLimit=opts.view?Math.floor((end-start)/60000)+1:n;
    const ticks=Math.min(tickLimit,Math.max(2,Math.floor((right-left)/(opts.bars?41:105))));
    let lastLabel=-Infinity;
    for(let k=0;k<ticks;k++){
      if(opts.view){
        const ratio=k/(ticks-1);
        content+=label(left+(right-left)*ratio,bottom+20,opts.tick({Time:start+(end-start)*ratio}),k===0?'start':k===ticks-1?'end':'middle');
        continue;
      }
      const i=Math.round((n-1)*k/Math.max(1,ticks-1));
      const x=horizontal(i);
      if(opts.time && k>0 && k<ticks-1 && (x-lastLabel<100||right-x<100))continue;
      if(id==='curve' && Math.abs(points[i].Offset)<40)continue;
      content+=label(x,bottom+20,opts.tick(points[i]),!opts.bars&&i===0?'start':!opts.bars&&i===n-1?'end':'middle');
      lastLabel=x;
    }
    if(id==='curve'){
      const zero=horizontal(points.findIndex(p=>p.Offset===0));
      content+=line(zero,top,zero,bottom,'strong-line')+label(zero,bottom+20,'0');
    }
    series.forEach((s,j)=>{
      const y=scales[opts.dual&&j>0?1:0],c='var(--'+s.color+')';
      const paths=new Map();
      let previous='',style='';
      points.forEach((p,i)=>{
        const v=p[s.key];
        if(!Number.isFinite(v)){if(!s.connectGaps)previous='';return}
        const x=horizontal(i),yy=y(v);
        if(opts.bars){
          const w=Math.max(2,bar*.31);
          content+='<rect x="'+(x+(j?1:-w-1))+'" y="'+Math.min(y(0),yy)+'" width="'+w+'" height="'+Math.abs(y(0)-yy)+'" fill="'+c+'"/>';
        }else{
          const xy=x.toFixed(2)+' '+yy.toFixed(2);
          if(previous){
            const next=s.segment?.(p)||'';
            const path=paths.get(next)||'';
            paths.set(next,path+(!path||style!==next?'M'+previous:'')+'L'+xy);
            style=next;
          }else{
            style=null;
          }
          if(!previous||n<=30||s.marker?.(p)){
            content+='<circle cx="'+x+'" cy="'+yy+'" r="2" fill="'+c+'"/>';
          }
          previous=xy;
        }
      });
      for(const [kind,path] of paths)content+='<path class="'+kind+'" fill="none" stroke="'+c+'" stroke-width="1.7" stroke-linejoin="round" d="'+path+'"/>';
    });
    svg.innerHTML=content+'<line y1="'+top+'" y2="'+bottom+'" stroke="var(--muted)" stroke-dasharray="3 3" visibility="hidden"/>';
    const cursor=svg.lastElementChild;
    let current=n-1;
    function show(i){
      if(!n)return;
      current=Math.max(0,Math.min(n-1,i));
      const x=horizontal(current),p=points[current];
      cursor.setAttribute('x1',x);cursor.setAttribute('x2',x);cursor.setAttribute('visibility','visible');
      tip.innerHTML='<b>'+(opts.title||opts.tick)(p)+'</b>'+series.map(s=>'<br>'+s.label+'　'+s.format(p[s.key],p)).join('')+(opts.extra?'<br>'+opts.extra(p):'');
      tip.hidden=false;
      tip.style.left=Math.max(0,Math.min(width-tip.offsetWidth,x>width/2?x-tip.offsetWidth-8:x+8))+'px';
    }
    function hide(){tip.hidden=true;cursor.setAttribute('visibility','hidden')}
    const cursors=opts.cursors||[];
    cursors.push({show,hide});
    const inspect=i=>cursors.forEach(c=>c.show(i));
    const clear=()=>cursors.forEach(c=>c.hide());
    function hover(e){
      const x=e.clientX-svg.getBoundingClientRect().left;
      let i=0;
      while(i+1<n && (horizontal(i)+horizontal(i+1))/2<x)i++;
      inspect(i);
    }
    if(opts.interactive)navigate(svg,left,right,hover);
    else svg.onpointermove=svg.onpointerdown=hover;
    svg.onpointerleave=svg.onblur=clear;
    svg.onfocus=()=>inspect(current);
    svg.onkeydown=e=>{
      if(e.key==='Escape')clear();
      if(e.key==='ArrowLeft'||e.key==='ArrowRight'){e.preventDefault();inspect(current+(e.key==='ArrowLeft'?-1:1))}
    };
    return {svg,horizontal,scales};
  }
  function drawCrossings(points,main,prices){
    const overlay=$('crossLinks');
    overlay.replaceChildren();
    if(!main)return;
    // Both plots share the same time scale. Account for the actual legend
    // heights and spacing between SVGs, including wrapped mobile legends.
    const bounds=overlay.getBoundingClientRect(),chart=main.svg.getBoundingClientRect();
    const zero=main.scales.at(-1)(0),gammaTop=chart.top-bounds.top;
    const priceTop=prices?prices.svg.getBoundingClientRect().top-bounds.top:0;
    let links='',gammaDots='',priceDots='';
    points.forEach((p,i)=>{
      if(!p.Crossing)return;
      const x=main.horizontal(i),linkX=chart.left-bounds.left+x;
      const color=p.Crossing>0?'var(--cross-up)':'var(--cross-down)';
      const dot=y=>'<circle class="cross-dot" cx="'+x+'" cy="'+y+'" r="4" fill="'+color+'"/>';
      gammaDots+=dot(zero);
      if(!prices||!Number.isFinite(p.Price))return;
      const y=prices.scales[0](p.Price);
      links+='<line x1="'+linkX+'" x2="'+linkX+'" y1="'+(gammaTop+zero)+'" y2="'+(priceTop+y)+'" stroke="'+color+'"/>';
      priceDots+=dot(y);
    });
    // Links sit behind the axis labels. Dots sit on top of their curves.
    overlay.innerHTML=links;
    main.svg.insertAdjacentHTML('beforeend',gammaDots);
    prices?.svg.insertAdjacentHTML('beforeend',priceDots);
  }
  const dec=v=>fmt(v,3);
  function priceGamma(r,reuse=false){
    if(!reuse)drag=null;
    const {layout,links}=state,split=layout==='split';
    const all=r.Line||[];
    const points=view?all.filter(p=>p.Time>=view.start&&p.Time<=view.end):all;
    let legend=r.Interpolated?'<span><i class="estimate"></i>Gamma 线性估算</span>':'';
    if(all.some(p=>p.Crossing))legend+='<span><i style="background:var(--cross-up)"></i>上穿零轴</span><span><i style="background:var(--cross-down)"></i>下穿零轴</span>';
    legend+='<button type="button" id="toggleCrossLinks" aria-controls="crossLinks">连线</button>';
    const price={key:'Price',label:r.Target+' 价格'+(split?' · USDT':' · 左轴'),color:'blue',grid:priceGrid,format:v=>fmt(v),tick:v=>fmt(v,0)};
    const gamma={key:'Gamma',label:r.Source+' Gamma'+(split?'':' · 右轴'),color:'buy',tick:dec,
      connectGaps:r.Source==='BTC',
      segment:p=>r.Source==='ETH'&&p.Gap?'estimate':'',
      marker:p=>r.Source==='ETH'&&p.Gap&&!p.Interpolated,
      format:(v,p)=>signed(v,4)+(p.Interpolated?'（线性估算）':'')+
        (p.Backfill==='mm_chain80'?'（MM 期权链重算）':p.Backfill?'（MM 实测）':'')};
    const series=split?[gamma]:[price,gamma];
    const span=view?view.end-view.start:all.at(-1)?.Time-all[0]?.Time;
    const tick=span>180*dayMs?p=>date(p.Time).slice(0,10):p=>stamp(p.Time);
    const axis={time:true,view,reuse,interactive:all.length>1,tick,title:p=>date(p.Time)+(p.Crossing>0?' · 上穿零轴':p.Crossing<0?' · 下穿零轴':''),cursors:[]};
    $('line').classList.toggle('tall',!split);
    $('priceLine').hidden=!split;
    const main=plot('line',points,series,{...axis,dual:!split,symmetricAxis:split?0:1,legend});
    const prices=split?plot('priceLine',points,[price],{...axis,none:'所选时间内没有可用价格'}):main;
    if(!split)$('priceLine').replaceChildren();
    drawCrossings(points,main,prices);
    const toggle=$('toggleCrossLinks'),overlay=$('crossLinks');
    if(!toggle)return;
    toggle.disabled=!all.some(p=>p.Crossing&&Number.isFinite(p.Price));
    function syncLinks(){
      const visible=links[layout]&&!toggle.disabled;
      toggle.setAttribute('aria-pressed',visible);
      toggle.title=toggle.disabled?'当前范围没有可连接的穿轴点':visible?'隐藏穿轴连线':'显示穿轴连线';
      // Keep the SVG measurable while hidden so resized links stay aligned.
      overlay.setAttribute('visibility',visible?'visible':'hidden');
    }
    toggle.onclick=()=>{links[layout]=!links[layout];syncLinks()};
    syncLinks();
  }
  function charts(){
    const r=data;
    const minute=p=>signed(p.Offset,0)+'m';
    priceGamma(r);
    plot('curve',r.Curve,[
      {key:'Up',label:'上穿 (%)',color:'buy',format:pct},
      {key:'Down',label:'下穿 (%)',color:'sell',format:pct}
    ],{symmetricAxis:0,tick:minute,extra:p=>'样本 '+p.NUp+' / '+p.NDown,none:'暂无完整穿轴窗口'});
    plot('lags',r.Lags,[
      {key:'Pearson',label:'Pearson',color:'blue',format:dec,tick:dec},
      {key:'Spearman',label:'Spearman',color:'buy',format:dec}
    ],{bars:true,symmetricAxis:0,tick:p=>signed(p.Offset,0),title:minute,extra:p=>'样本 '+p.N});
    const best=r.Lags.filter(p=>p.Spearman!=null).sort((a,b)=>Math.abs(b.Spearman)-Math.abs(a.Spearman))[0];
    $('lagNote').textContent=best?'绝对秩相关最高 · '+(best.Offset===0?'同期':(best.Offset>0?'Gamma 领先 ':'价格领先 ')+Math.abs(best.Offset)+' 分钟')+' · ρ '+dec(best.Spearman)+' · '+best.N+' 对样本':'暂无可比较的变化序列';
    plot('rolling',r.Rolling,[
      {key:'IC',label:'Gamma 与未来收益相关系数 · 左轴',color:'blue',format:dec},
      {key:'Hit',label:'方向命中率 · 右轴',color:'buy',format:pct,tick:v=>fmt(v,1)+'%'}
    ],{dual:true,time:true,tick:p=>stamp(p.Time).slice(0,5),title:p=>date(p.Time),extra:p=>'样本 '+p.N});
  }
  let resize;
  window.addEventListener('resize',()=>{
    clearTimeout(resize);
    resize=setTimeout(()=>{if(data&&!$('report').hidden)charts()},120);
  });
  const currentLink=document.querySelector('.app-links a[aria-current="page"]');
  if(currentLink)currentLink.scrollIntoView({block:'nearest',inline:'center'});
  load($('refresh'));
})();

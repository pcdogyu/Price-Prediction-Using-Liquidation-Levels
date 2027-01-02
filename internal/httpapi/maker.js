'use strict';
(() => {
  const $ = id => document.getElementById(id);
  const base = document.querySelector('meta[name="app-base"]').content;
  const iso = ms => new Date(ms+28800000).toISOString().slice(0,16);
  const stamp = ms => ms ? iso(ms).replace('T',' ') : '—';
  const num = Number.isFinite;
  const fmt = (v,d=2) => num(v)?v.toLocaleString('zh-CN',{maximumFractionDigits:d}):'—';
  const compact = v => !num(v)?'—':Math.abs(v)>=1e8?fmt(v/1e8)+'亿':Math.abs(v)>=1e4?fmt(v/1e4)+'万':v&&Math.abs(v)<.01?v.toPrecision(2):fmt(v);
  const signed = v => (v>0?'+':'')+compact(v);
  const tone = v => v>0?'up':v<0?'down':'';
  const detail = v => '<b class="'+tone(v)+'" title="'+fmt(v,6)+'">'+signed(v)+'</b>';
  const period = m => m>1440?m/1440+'天':m>=60?m/60+'小时':m+'分钟';
  const metric = (k,v,cls) => '<div'+(cls?' class="'+cls+'"':'')+'><dt>'+k+'</dt><dd>'+v+'</dd></div>';
  const labels = {Change:'净 GEX 变化',Position:'持仓 GEX',Trade:'成交 GEX'};
  const modes = {BTC:'Change',ETH:'Change'}, pain = {};
  const crossModes = {BTC:'index',ETH:'index'};
  let report, timer, controller, focusHash=true;
  const atParam = new URLSearchParams(location.search).get('at');
  if (atParam && /^\d{13}$/.test(atParam)) $('at').value=iso(+atParam);

  function table(a) {
    const key=modes[a.Coin], rows=a.Windows;
    const scale=k=>Math.max(1,...rows.map(r=>Math.abs(r[k]||0)));
    const amount=(r,k)=>{
      const n=r[k],w=100*Math.sqrt(Math.abs(n||0)/scale(k));
      return '<td class="amount '+tone(n)+'" style="--w:'+w+'%" title="'+fmt(n,6)+'">'+signed(n)+(k==='Change'&&r.Snapshots?'*':'')+'</td>';
    };
    return '<table><thead><tr><th>周期</th><th class="amount">'+labels[key]+'</th><th>主动买入</th><th>主动卖出</th><th class="amount">权利金净额</th></tr></thead><tbody>'+
      rows.map(r=>'<tr><td>'+period(r.Minutes)+'</td>'+amount(r,key)+'<td>'+compact(r.Buy)+'</td><td>'+compact(r.Sell)+'</td>'+
        (num(r.Premium)?amount(r,'Premium'):'<td class="amount dim" title="完整分钟 '+r.Coverage+' / '+r.Minutes+'">'+(r.Coverage?'覆盖 '+Math.floor(r.Coverage/r.Minutes*100)+'%':'暂无数据')+'</td>')+'</tr>').join('')+'</tbody></table>';
  }

  function flipRegime(a) {
    const label=$('at').value?'回看时效应':'当前效应';
    if(a.Index.State!=='ok'||!num(a.Spot)||!num(a.Flip)||a.Spot<=0||a.Flip<=0)return metric(label,'—','mm-regime');
    const side=Math.sign(a.Spot-a.Flip);
    if(!side)return metric(label,'位于翻转点','mm-regime');
    // Older snapshots lack the repriced side sign but retain net GEX at the index price.
    const sign=Math.abs(a.FlipAboveSign)===1?side*a.FlipAboveSign:Math.sign(a.Index.NetGEXUSD);
    const value=sign>0?'磁吸效应':sign<0?'追涨杀跌':'方向未知';
    return metric(label+' · Flip '+(side>0?'上方':'下方'),'<strong class="'+tone(sign)+'">'+value+'</strong>','mm-regime');
  }

  const effect=e=>'<strong class="'+tone(e.Effect)+'">'+(e.Effect>0?'磁吸效应':e.Effect<0?'波动放大':'方向未知')+'</strong>';
  function crossingHistory(a) {
    const h=a.Crossings, events=h?.Events||[], c=h?.Current;
    const extended=h?.Minutes===10080;
    const range=extended?'7 天':'3 天';
    const now=$('at').value?'回看时':'当前';
    const status=c?'<span>'+now+'收盘价 <b>'+fmt(c.Price)+'</b></span><span>'+(c.Direction>0?'高于':c.Direction<0?'低于':'等于')+' Flip '+fmt(c.Flip)+'</span>'+
      (c.Direction?effect(c):''):'暂无有效价格或 Flip';
    const head='<details class="crossings"><summary>价格穿越 Gamma Flip 历史 <small><span>'+range+'内 '+events.length+' 次</span>'+status+'</small></summary>'+
      '<p>'+(extended?'近 3 天未确认穿越，已扩展至 7 天。':'')+'按币安 1 分钟收盘价确认，时间为北京时间。有效对比 '+(h?.Compared||0)+' 分钟。</p>';
    if(!events.length)return head+'<p class="empty">'+(h?.Compared?'所选范围内未确认穿越。':'所选范围缺少连续收盘价或有效 Flip 快照。')+'</p></details>';
    return head+'<div class="mm-scroll mm-history"><table><thead><tr><th>确认时间</th><th>方向</th><th>Flip 价 <span class="unit">USDT</span></th><th>收盘价 <span class="unit">USDT</span></th><th>穿越后效应</th></tr></thead><tbody>'+
      events.slice().reverse().map(e=>{
        const t=stamp(e.At);
        return '<tr><td>'+t.slice(0,10)+' <time>'+t.slice(11)+'</time></td><td class="'+tone(e.Direction)+'">'+(e.Direction>0?'↑ 上穿':'↓ 下穿')+
          '</td><td title="'+fmt(e.Flip,6)+'">'+fmt(e.Flip)+'</td><td title="'+fmt(e.Price,6)+'">'+fmt(e.Price)+'</td><td>'+effect(e)+'</td></tr>';
      }).join('')+'</tbody></table></div></details>';
  }

  function asset(a) {
    const id=a.Coin, net=a.Index.NetGEXUSD, day=a.Windows[5], p=a.Progress;
    const mode=a.Index.State==='ok'?(net>0?'高抛低吸':net<0?'追涨杀跌':'中性'):({stale:'数据已过期',partial:'覆盖不全'}[a.Index.State]||'暂无数据');
    const dates=Object.keys(a.Pain||{}).filter(d=>/^\d{4}-\d{2}-\d{2}$/.test(d)).sort();
    if(!dates.includes(pain[id]))pain[id]=dates[0];
    const opts=dates.map(d=>'<option '+(d===pain[id]?'selected':'')+'>'+d+'</option>').join('');
    const picker=opts?' <select aria-label="'+id+' 最大痛点到期日" class="expiry">'+opts+'</select>':'';
    const load=p.Total?(p.Finished?'本轮已扫描':'扫描中')+' '+p.Done+'/'+p.Total+' 项'+(p.Failed?' · '+p.Failed+' 项失败':''):'等待扫描';
    return '<section id="'+id+'" class="surface mm-asset" style="--coin:'+(id==='BTC'?'#e5ad53':'#8298fa')+'">'+
      '<header class="mm-head"><div class="mm-title"><h2>'+id+'</h2><span class="mm-price">'+fmt(a.Spot)+'</span><small>指数价 · USDT</small></div>'+
      '<div class="mm-index"><small>做市商指数 · 估算</small><strong class="'+tone(net)+'">'+mode+'</strong><small>净 GEX</small>'+detail(net)+'<small>'+stamp(a.Index.Time)+'</small></div></header>'+
      '<dl class="mm-grid">'+metric('正 GEX · Call',detail(a.Positive))+metric('负 GEX · Put',detail(a.Negative))+metric('Gamma 翻转点',fmt(a.Flip))+metric('Gamma 墙',fmt(a.Wall))+metric('看涨墙',fmt(a.CallWall))+metric('看跌墙',fmt(a.PutWall))+
      metric('持仓量 · '+id,compact(a.OI))+metric('持仓 Put/Call',fmt(a.PCR,3))+flipRegime(a)+
      metric('平值 IV · 24h',num(a.IV)?fmt(a.IV*100)+'%':'—')+metric('预计波幅 · 24h',num(a.Move)?'±'+fmt(a.Move):'—')+metric('最大痛点'+picker,'<span class="pain">'+fmt(a.Pain?.[pain[id]])+'</span>','mm-pain')+'</dl>'+
      '<div class="mm-main"><div class="mm-chart"><div class="mm-sub"><h3>敞口、权利金与标的价格</h3><small>每 '+period(report.Step)+' · '+a.Bars.filter(b=>num(b.Premium)).length+'/'+a.Bars.length+' 根权利金柱完整</small></div>'+figure('trend',id+' 净 GEX、GEX 变化、权利金净额和标的价格，Gamma Flip 及上穿下穿')+
      '<div class="price-key"><span class="index-line">标的价格</span><span class="flip-line">Gamma Flip</span><span class="up"></span><span class="down"></span>'+
      '<select class="cross-mode" aria-label="'+id+' 穿越标记口径"><option value="index">指数价交点</option><option value="close" '+(crossModes[id]==='close'?'selected':'')+'>1 分钟确认</option></select></div></div>'+
      '<div><div class="mm-sub"><h3>多周期流向</h3>'+
      '<small class="flow-key"><span class="up">← 净流入</span><span class="down">净流出 →</span></small>'+
      '<select class="mode" aria-label="'+id+' GEX 口径">'+Object.entries(labels).map(([k,v])=>'<option value="'+k+'" '+(modes[id]===k?'selected':'')+'>'+v+'</option>').join('')+'</select></div>'+
      '<div class="mm-scroll flows">'+table(a)+'</div><p class="mm-foot"><span>最近 1 分钟权利金 '+detail(a.Latest?.Premium)+'</span><span>24h 成交量 <b>'+compact(day.Volume)+' '+id+'</b></span><span>成交 Put/Call <b>'+fmt(day.VolumePCR,3)+'</b></span></p></div>'+
      crossingHistory(a)+'</div>'+
      '<details class="distribution"><summary>行权价与到期日分布 <small>'+(a.Levels?.length||0)+' 个行权价 · '+(a.Expiries?.length||0)+' 个到期日</small></summary><div class="mm-dist">'+figure('strikes',id+' 按行权价的净 GEX')+figure('expiryPlot',id+' 按到期日的净 GEX')+'</div></details>'+
      '<details class="archive"><summary>365 天历史回补 <small>'+load+' · '+(a.Archive?.length||0)+' 天可查样本</small></summary>'+
      '<p>按 UTC 日汇总可查询合约，可能缺少已到期合约。样本单列，只有成交笔数核对一致的完整分钟才补入上表。'+(p.Updated?' 最近检查 '+stamp(p.Updated):'')+'</p><div class="mm-scroll mm-history"></div></details></section>';
  }
  function figure(cls,label){
    return '<figure><canvas tabindex="0" class="'+cls+'" aria-label="'+label+'，左右键查看明细"></canvas><figcaption></figcaption></figure>';
  }
  function archive(a){
    $(a.Coin).querySelector('.archive .mm-history').innerHTML=a.Archive?.length?
      '<table><thead><tr><th>日期</th><th>合约数</th><th>成交量</th><th>主动买入</th><th>主动卖出</th><th>样本净额</th></tr></thead><tbody>'+
      a.Archive.map(d=>'<tr><td>'+new Date(d.At).toISOString().slice(0,10)+'</td><td>'+d.Contracts+'</td><td>'+compact(d.Calls+d.Puts)+'</td><td>'+compact(d.Buy)+'</td><td>'+compact(d.Sell)+'</td><td>'+detail(d.Buy-d.Sell)+'</td></tr>').join('')+'</tbody></table>':'<p>暂无已核验的日样本。</p>';
  }

  const session=d=>Math.floor((d.Start+d.Minutes*60000+57600000)/86400000);
  function priceMarkers(bars,confirmed){
    const markers=[];
    let side=0;
    bars.forEach((d,i)=>{
      if(confirmed){
        for(const e of d.Crosses||[]){
          markers.push({i,pos:i-.5+(e.At-d.Start)/(d.Minutes*60000),price:e.Flip,dir:e.Direction,event:e});
        }
        return;
      }
      const prev=bars[i-1];
      if(!num(d.Spot)||!num(d.Flip)){side=0;return}
      if(!prev||session(prev)!==session(d))side=0;
      const delta=d.Spot-d.Flip, dir=Math.sign(delta);
      if(!dir)return; // A touch needs a strict exit on the opposite side.
      if(side===-dir){
        const before=Math.abs(prev.Spot-prev.Flip), fraction=before/(before+Math.abs(delta));
        const pos=i-1+fraction;
        markers.push({i:Math.round(pos),pos,price:prev.Flip+fraction*(d.Flip-prev.Flip),dir});
      }
      side=dir;
    });
    return markers;
  }

  function draw(canvas,a,index) {
    const width=canvas.clientWidth,height=canvas.clientHeight;
    if(!width||!height)return;
    const ratio=Math.min(2,devicePixelRatio||1), ctx=canvas.getContext('2d');
    canvas.width=width*ratio;canvas.height=height*ratio;ctx.scale(ratio,ratio);
    const style=getComputedStyle(canvas), css=k=>style.getPropertyValue('--'+k).trim();
    const trend=canvas.className==='trend',strike=canvas.className==='strikes',mode=modes[a.Coin];
    const data=(trend?a.Bars:strike?a.Levels:a.Expiries)||[], n=data.length;
    const confirmed=crossModes[a.Coin]==='close';
    const markers=trend?priceMarkers(data,confirmed):[];
    const series=trend?[['Net','净 GEX · USD / 1%'],[mode,labels[mode]+' · USD / 1%'],['Premium','权利金净额 · USDT'],['Spot','标的价格 · USDT']]:[['net_gex_usd',strike?'行权价 · 净 GEX':'到期日 · 净 GEX']];
    const left=width<460?76:85,step=(width-left-9)/Math.max(n,1),x=i=>left+(i+.5)*step;
    const line=(x1,y1,x2,y2,c)=>{ctx.strokeStyle=c;ctx.beginPath();ctx.moveTo(x1,y1);ctx.lineTo(x2,y2);ctx.stroke()};
    const text=(v,x,y,align='left',color=css('muted'))=>{ctx.textAlign=align;ctx.fillStyle=color;ctx.fillText(v,x,y)};
    const label=(v,full)=>trend?stamp(v.Start).slice(full?5:report.Step>=15?5:11,full||report.Step<15?16:10):strike?fmt(v.strike,0):v.expiry.slice(full?0:5);
    ctx.font='12px system-ui';
    series.forEach(([key,title],j)=>{
      const values=data.map(d=>d[key]).filter(num),price=key==='Spot',curve=key==='Net'||price;
      const extra=trend?64:0,band=(height-24-extra)/series.length,top=band*j+26,h=band-34+(price?extra:0);
      const stroke=css(price?'blue':'coin');
      text(title,1,top-10,'left',css('text'));
      if(price){
        values.push(...data.map(d=>d.Flip).filter(num),...markers.map(m=>m.price));
        const point=data[index??n-1],flip='Flip '+fmt(point?.Flip);
        text(flip,width-4,top-10,'right',css('purple-light'));
        const right=width-18-ctx.measureText(flip).width;
        if(right>ctx.measureText(title+'  '+fmt(point?.Spot)).width)text(fmt(point?.Spot),right,top-10,'right',stroke);
        const legend=canvas.closest('.mm-main').querySelector('.price-key');
        const up=markers.filter(m=>m.dir>0).length;
        legend.querySelector('.up').textContent='▲ 上穿 '+up;
        legend.querySelector('.down').textContent='▼ 下穿 '+(markers.length-up);
      }
      if(!values.length){text('暂无完整数据',width/2,top+h/2,'center');return}
      const max=Math.max(...values),min=Math.min(...values),pad=Math.max(.01,(max-min)*(price ? .15 : .09),price?0:Math.abs(max)*.002);
      const high=curve?max+pad:Math.max(Math.abs(min),Math.abs(max),.01), low=curve?min-pad:-high;
      const y=v=>top+h*(high-v)/(high-low);
      for(const v of [high,(low+high)/2,low]){
        line(left,y(v),width,y(v),css('line'));text(price?fmt(v):compact(v),left-6,y(v)+4,'right');
      }
      if(low<0&&high>0)line(left,y(0),width,y(0),css('muted'));
      ctx.lineWidth=1.5;
      data.forEach((d,i)=>{
        if(trend&&Math.floor((d.Start+57600000)/86400000)!==Math.floor((d.Start+report.Step*60000+57600000)/86400000)){
          ctx.setLineDash([3,4]);line(x(i),top,x(i),top+h,css('spot'));ctx.setLineDash([]);
        }
        const v=d[key];if(!num(v))return;
        if(curve){
          if(i&&num(data[i-1][key]))line(x(i-1),y(data[i-1][key]),x(i),y(v),stroke);
          else {ctx.fillStyle=stroke;ctx.fillRect(x(i)-1,y(v)-1,2,2)}
        }else{
          const bar=Math.min(38,Math.max(1,step*.76));
          ctx.fillStyle=css(v>=0?'buy':'sell');ctx.fillRect(x(i)-bar/2,y(0),bar,y(v)-y(0));
        }
      });
      if(price){
        ctx.strokeStyle=ctx.fillStyle=css('purple-light');
        ctx.setLineDash([5,3]);ctx.beginPath();
        data.forEach((d,i)=>{
          if(!num(d.Flip))return;
          if(i&&num(data[i-1].Flip)&&session(data[i-1])===session(d))ctx.lineTo(x(i),y(d.Flip));
          else {ctx.moveTo(x(i),y(d.Flip));ctx.fillRect(x(i)-1,y(d.Flip)-1,2,2)}
        });
        ctx.stroke();ctx.setLineDash([]);
        for(const m of markers){
          const px=x(m.pos),py=y(m.price)+m.dir*2;
          m.center=py+m.dir*6;
          ctx.fillStyle=css(m.dir>0?'buy':'sell');ctx.strokeStyle=css('panel');
          ctx.beginPath();ctx.moveTo(px,py);ctx.lineTo(px-5,py+9*m.dir);ctx.lineTo(px+5,py+9*m.dir);
          ctx.closePath();ctx.stroke();ctx.fill();
        }
      }
      ctx.lineWidth=1;
      if(num(index))line(x(index),top,x(index),top+h,css('text'));
    });
    const count=Math.min(n,Math.max(2,Math.floor((width-left)/80)));
    for(let i=0;i<count;i++){
      const k=Math.round(i*(n-1)/Math.max(1,count-1));
      text(label(data[k],false),x(k),height-5,i===0?'left':i===count-1?'right':'center');
    }
    const tip=canvas.nextElementSibling;
    tip.textContent=trend?(confirmed?'永续合约 1 分钟收盘确认':'指数价与 Flip 的图上交点')+' · 金色虚线标注交割 · 移动指针或用左右键查看':'移动指针或用左右键查看各档敞口';
    if(!n){tip.textContent='当前快照缺少分布数据';return}
    if(num(index)){
      const d=data[index];
      tip.textContent=label(d,true)+'  '+series.map(([k,title])=>{
        if(k==='Spot')return (num(d.Spot)?'标的价格 '+fmt(d.Spot)+' USDT（采样 '+stamp(d.SpotTime).slice(5)+'）':'标的价格 —')+'  Gamma Flip '+fmt(d.Flip);
        return title.split(' ·')[0]+' '+signed(d[k]);
      }).join('  ')+(strike?'  Call OI '+fmt(d.call_oi)+'  Put OI '+fmt(d.put_oi):'')+(d.Snapshots?' · 链快照':'');
      for(const m of markers.filter(m=>m.i===index)){
        const dir=m.dir>0?'▲ 上穿':'▼ 下穿';
        tip.textContent+=' · '+(m.event?stamp(m.event.At).slice(5)+' 永续收盘 '+fmt(m.event.Price)+' '+dir+' Flip '+fmt(m.price):'指数价'+dir+' 约 '+fmt(m.price));
      }
    }
    const move=i=>draw(canvas,a,Math.min(n-1,Math.max(0,i)));
    canvas.onpointermove=e=>{
      const rect=canvas.getBoundingClientRect(),px=e.clientX-rect.left,py=e.clientY-rect.top;
      let selected=Math.floor((px-left)/step),nearest=8;
      for(const m of markers){
        const distance=Math.hypot(px-x(m.pos),py-m.center);
        if(distance<nearest){nearest=distance;selected=m.i}
      }
      move(selected);
    };
    canvas.onpointerleave=()=>draw(canvas,a);
    canvas.onkeydown=e=>{if(['ArrowLeft','ArrowRight'].includes(e.key)){e.preventDefault();move((index??n-1)+(e.key==='ArrowLeft'?-1:1))}};
  }

  const plots=new ResizeObserver(entries=>entries.forEach(e=>e.target.redraw?.()));
  function render(data){
    const first=!report;
    const opened=new Set([...document.querySelectorAll('.mm-asset details[open]')].map(d=>d.closest('.mm-asset').id+d.className));
    const active=document.activeElement, parent=active?.closest('.mm-asset');
    const selector=parent&&active.className?'.'+active.className:parent&&active.tagName==='SUMMARY'?'.'+active.parentNode.className+' summary':null;
    report=data;plots.disconnect();
    const assets=[...data.Assets].sort((a,b)=>Number(b.Coin==='ETH')-Number(a.Coin==='ETH'));
    $('assets').innerHTML=assets.map(asset).join('');
    for(const a of assets){
      const root=$(a.Coin),find=s=>root.querySelector(s);
      for(const c of root.querySelectorAll('canvas')){
        c.redraw=()=>draw(c,a);plots.observe(c);
      }
      find('.mode').onchange=e=>{modes[a.Coin]=e.target.value;find('.flows').innerHTML=table(a);find('.trend').redraw()};
      find('.cross-mode').onchange=e=>{crossModes[a.Coin]=e.target.value;find('.trend').redraw()};
      if(find('.expiry'))find('.expiry').onchange=e=>{pain[a.Coin]=e.target.value;find('.pain').textContent=fmt(a.Pain[e.target.value])};
      find('.archive').ontoggle=()=>{if(find('.archive').open)archive(a)};
      for(const d of root.querySelectorAll('details'))d.open=(first&&d.className==='crossings')||opened.has(a.Coin+d.className);
      find('.distribution').ontoggle=()=>{if(find('.distribution').open){find('.strikes').redraw();find('.expiryPlot').redraw()}};
      if(find('.archive').open)archive(a);
    }
    if(selector)$(parent.id)?.querySelector(selector)?.focus({preventScroll:true});
    if(focusHash&&['#BTC','#ETH'].includes(location.hash))$(location.hash.slice(1)).scrollIntoView();
    focusHash=false;
  }
  const redraw=()=>document.querySelectorAll('.mm canvas').forEach(c=>c.redraw?.());
  new MutationObserver(redraw).observe(document.documentElement,{attributes:true,attributeFilter:['class','data-theme','style']});
  async function load(){
    clearTimeout(timer);controller?.abort();
    const current=controller=new AbortController(),stop=setTimeout(()=>current.abort(),25000);
    const button=$('reload'),status=$('status'),at=$('at').value;
    button.disabled=true;button.setAttribute('aria-busy','true');$('live').hidden=!at;
    status.className='';status.textContent='正在更新…';
    try{
      const url=new URL(base+'api/v1/market-maker',location.href);
      url.searchParams.set('span',$('span').value);
      if(at)url.searchParams.set('at',Date.parse(at.slice(0,16)+':00+08:00'));
      const response=await fetch(url,{signal:current.signal,cache:'no-store'});
      if(!response.ok)throw Error(response.status===400?'请选择最近 365 天内的有效时间':'读取失败，请重试');
      const data=await response.json();if(current!==controller)return;
      render(data);
      status.textContent=(at?'历史回看':'实时')+' · 统计至 '+stamp(data.End)+' · GEX 为 USD / 1%，权利金为 USDT';
    }catch(e){
      if(current===controller){status.className='error';status.textContent=(e.name==='AbortError'?'请求超时，请重试':e.message)+(report?' · 保留上次结果 '+stamp(report.End):'')}
    }finally{
      clearTimeout(stop);
      if(current===controller){button.disabled=false;button.removeAttribute('aria-busy');if(!at)timer=setTimeout(load,60000)}
    }
  }
  $('span').onchange=$('reload').onclick=load;
  $('at').onchange=load;
  $('live').onclick=()=>{$('at').value='';history.replaceState(null,'',location.pathname+location.hash);load()};
  const panel=document.querySelector('.mm-telegram'),token=$('tg-token'),chat=$('tg-chat');
  const retry=$('tg-retry'),clear=$('tg-clear'),state=$('tg-state');
  function showSettings(v,field){
    const enabled=!!v.enabled_at,hasToken=v.has_token||enabled;
    if(!field||field==='chat')chat.value=v.chat_id||'';
    if(!field||field==='token')token.value='';
    token.placeholder=hasToken?'已保存，输入新 Token 可替换':'输入机器人 Token';
    clear.hidden=!hasToken&&!v.chat_id;
    $('tg-use-alerts').hidden=!clear.hidden;
    retry.hidden=true;
    const delivery={sent:'最近图文推送成功',text_only:'最近仅发送文字，截图未送达',failed:'最近推送失败，请检查设置和群组权限',sending:'最近一次推送尚未确认'}[v.delivery];
    state.className=['failed','text_only'].includes(v.delivery)?'error':enabled?'up':'';
    state.textContent=enabled?'已启用'+(delivery?' · '+stamp(v.attempt_at)+' '+delivery:''):
      hasToken?'未启用 · 待保存群组 ID':v.chat_id?'未启用 · 待保存机器人 Token':'未启用';
  }
  async function telegram(action,button,field){
    if(panel.hasAttribute('aria-busy'))return;
    const test=action==='test',read=action==='read',reuse=action==='reuse',isToken=field==='token';
    const result=field?$('tg-'+field+'-result'):state,focus=document.activeElement;
    const opts={method:read?'GET':field||reuse?'POST':'DELETE',cache:'no-store'};
    if(field||reuse){
      const body=reuse?{use_alerts:true}:isToken?{token:token.value.trim()}:{chat_id:chat.value.trim()};
      if(test)body.test=field;
      opts.headers={'Content-Type':'application/json'};
      opts.body=JSON.stringify(body);
    }
    panel.setAttribute('aria-busy','true');
    button.setAttribute('aria-busy','true');
    const controls=panel.querySelectorAll('input,button');
    for(const c of controls)c.disabled=true;
    result.className='';
    result.textContent=test?'正在测试…':read?'正在读取设置…':field||reuse?'正在保存…':'正在关闭…';
    const ctrl=new AbortController(),timeout=setTimeout(()=>ctrl.abort(),test&&!isToken?65000:18000);
    try{
      const res=await fetch(base+'api/v1/market-maker/telegram',{...opts,signal:ctrl.signal});
      const v=await res.json().catch(()=>null);
      if(!res.ok||!v||(test&&!v.ok)){
        result.className='error';
        result.textContent=res.status===401?'请先登录':v?.detail||'操作失败，请重试';
        if(read)retry.hidden=false;
        return;
      }
      if(test){
        result.className='up';
        result.textContent=isToken?'验证成功，机器人 Token 有效。':'BTC 和 ETH 测试消息已分别发送，请在群组中查看。';
        return;
      }
      showSettings(v,field);
      if(!field||isToken)$('tg-chat-result').textContent='';
      if(!field)$('tg-token-result').textContent='';
      if(field){
        result.className='up';
        result.textContent=isToken?'机器人 Token 已保存。':'群组 ID 已保存。';
      }else if(!read&&!reuse)state.textContent='已关闭并清除';
    }catch(e){
      result.className='error';
      result.textContent=e.name==='AbortError'?'请求超时，请确认结果后重试':'网络异常，请重试';
      if(read)retry.hidden=false;
    }finally{
      clearTimeout(timeout);
      button.removeAttribute('aria-busy');
      panel.removeAttribute('aria-busy');
      for(const c of controls)c.disabled=!retry.hidden&&c!==retry;
      if(panel.contains(focus)&&document.activeElement===document.body)(focus.hidden?token:focus).focus({preventScroll:true});
    }
  }
  for(const field of ['token','chat']){
    const form=$('tg-'+field+'-form'),input=$('tg-'+field),test=$('tg-'+field+'-test');
    form.onsubmit=e=>{e.preventDefault();telegram('save',form.querySelector('[type=submit]'),field)};
    test.onclick=()=>{if(field==='token'||input.reportValidity())telegram('test',test,field)};
    input.oninput=()=>{$('tg-'+field+'-result').textContent=''};
  }
  $('tg-use-alerts').onclick=()=>telegram('reuse',$('tg-use-alerts'));
  clear.onclick=()=>{if(confirm('关闭穿越通知并清除已保存的 Token 和群组 ID？'))telegram('clear',clear)};
  retry.onclick=()=>telegram('read',retry);
  telegram('read',retry);
  load();
})();

'use strict';
(() => {
const $ = id => document.getElementById(id);
let state, pending = false, changing = false;
let bound=false,relayTimer, connected=false, connecting=false, enabled=false, capacity=0, mediaEpoch=0;
const pages={overview:'首页',move:'视频搬移',library:'媒体库',devices:'设备管理',remote:'远程播放',transcode:'视频转码',disk:'媒体硬盘',samba:'文件共享',settings:'系统设置'};
function navigate(){
  const hash=location.hash.slice(1);
  const page=Object.hasOwn(pages,hash)?hash:'overview';
  const system=['settings','disk','samba','remote','transcode'].includes(page);
  for(const link of document.querySelectorAll('nav a, #systemTabs a')){
    const active=link.id==='settingsNav'?system:link.hash==='#'+page;
    if(active)link.setAttribute('aria-current','page');
    else link.removeAttribute('aria-current');
  }
  $('pageTitle').textContent=pages[page];
  document.title=pages[page]+' · LitePlay';
  $('systemTabs').hidden=!system;
  for(const el of document.querySelectorAll('[data-page]'))el.hidden=el.dataset.page!==page;
  $('dashboard').hidden=!connected||!['overview','library','devices'].includes(page);
  $('offline').hidden=connected||connecting||!['overview','library','devices'].includes(page);
  $('add').hidden=!connected||!['overview','devices'].includes(page);
  $('probe').disabled=!connected||!enabled;
  if((page==='devices'||page==='library') && connected) refreshRecycle();
  if(page==='transcode' && connected) pollEncode();
  else if(page==='transcode') $('encNotice').textContent='请先挂载硬盘并启动播放服务。';
}
window.addEventListener('hashchange',()=>{
  navigate();
  window.scrollTo(0,0);
  if(['#remote','#move'].includes(location.hash)&&!$('home').hidden){relayStatus().catch(()=>{});moveStatus();}
});
document.addEventListener('admin-ready',()=>{
  connected=true;
  connecting=false;
  $('deviceSummary').textContent=$('count').textContent+' 台';
  navigate();
});
document.addEventListener('media-unauthorized',()=>{
  if(!$('home').hidden)api('session').catch(()=>{});
});
document.addEventListener('media-disconnected',()=>{
  connected=false;
  badge('running','播放服务离线',false);
  $('running').classList.add('neutral');
  navigate();
});
async function connectMedia(){
  const epoch=++mediaEpoch;
  connecting=state.running;
  window.mediaConsole.reset();
  if(!state.running)return;
  badge('running','连接中',false);

  try{
    await api('media');
    if(epoch===mediaEpoch)await window.mediaConsole.load();
    if(epoch===mediaEpoch)moveStatus();
  }catch{
    if(epoch!==mediaEpoch)return;
    connecting=false;
    window.mediaConsole.reset();
    $('headline').textContent='暂时无法访问播放服务';
    $('summary').textContent='稍后点击刷新重试。仍可管理媒体硬盘和系统设置。';
  }
}
function estimate(){
  const gb=Number($('movieSize').value),minutes=Number($('movieTime').value);
  const rate=gb*8000/(minutes*60);
  $('bitrate').textContent=gb>0&&minutes>0?
    '平均约 '+rate.toFixed(1)+' Mbps。预留 50% 余量，建议稳定达到 '+(rate*1.5).toFixed(1)+' Mbps。'+
    (capacity?(rate>capacity?'本次实测低于平均码率。':rate*1.5>capacity?'实测余量较小，复杂画面可能卡顿。':'本次测速有余量，还需检查手机网络。'):''):
    '按十进制 GB 估算，数据只在本页计算。';
}
$('movieSize').oninput=$('movieTime').oninput=estimate;
function clearProbe(){
  capacity=0;
  $('probeSpeed').textContent=$('probeDelay').textContent='—';
  $('testState').textContent='未测速';
  $('probeHint').textContent='请在远程播放空闲时测试。实际速率受家庭上行、中转出网和网络质量影响。';
  estimate();
}
$('probe').onclick=busy(async()=>{
  clearProbe();
  $('testState').textContent='测速中';
  $('probeHint').textContent='正在通过加密中转传输合成数据，最多约 9 秒…';
  let result;
  try{ result=await window.mediaConsole.probe(); }
  catch(e){ clearProbe(); throw e; }
  const {status,mbps,firstMS,bytes}=result;
  const reason={disabled:'请先启用远程播放，等待几秒再刷新。',wait:'两次测速至少间隔 15 秒。',playing:'正在远程播放，请停止播放后再测。',quota:'本月剩余额度不足 4 MiB。',unreachable:'未收到测试数据。请检查连接状态和中转绑定端口。'};
  if(reason[status]){
    $('testState').textContent='未完成';
    $('probeHint').textContent=reason[status];
    return;
  }
  $('testState').textContent=status==='ok'?'已完成':'传输未完成';
  $('probeDelay').textContent=firstMS;
  $('probeSpeed').textContent=mbps.toFixed(2);
  capacity=status==='ok'?mbps:0;
  $('probeHint').textContent=status!=='ok'?'只收到 '+(bytes/1048576).toFixed(2)+' MiB，结果仅供参考。请检查丢包和带宽后重试。':
    '请对照下方影片码率。若带宽不足，先检查家庭上行和云服务器出网限速。若余量充足，比较手机蜂窝网络、外部 Wi-Fi 和 VPN 分流。';
  estimate();
  await relayStatus();
});
async function relayStatus(reset=false){
  const info=await api('relay-status');
  if(reset){
    $('relayMode').value=info.enabled?'on':'off';
    $('relayLimit').value=info.limit;
    $('linkFile').value='';
    bound=info.bound;
    $('saveRelay').disabled=false;
  }
  badge('relayState',info.online?'中转在线':info.enabled?'等待连接':info.bound?'已关闭':'未绑定',info.online);
  enabled=info.enabled;
  relayOnline=!!info.online;
  if(state)moveGuide(moveInfo);
  $('probe').disabled=!enabled||!connected;
  $('remoteSummary').textContent=$('relayState').textContent;
  $('relayNote').textContent=info.enabled?
    '已有设备请在家庭 Wi-Fi 下打开新版 App，从播放设置里同步远程播放。只允许一条远程视频流。':
    '只有已配对的设备可以观看。绑定文件包含私密凭据，请勿分享。';
  $('relayUsage').textContent='本月远程响应数据约 '+(info.used/1e9).toFixed(3)+' / '+info.limit+' GB，不含网络开销。'+
    (info.enabled&&!info.online?'请确认播放服务正在运行，且中转机 TCP '+(info.port||7099)+' 可达。':'');
}
$('checkRelay').onclick=busy(()=>relayStatus());
$('saveRelay').onclick=busy(async()=>{
  const file=$('linkFile').files[0];
  const Limit=Number($('relayLimit').value), Enabled=$('relayMode').value==='on';
  if(!bound&&!file)throw Error('请先选择 .lpr 绑定文件。');
  if(!Number.isInteger(Limit)||Limit<1||Limit>1000)throw Error('流量上限应为 1 到 1000 的整数。');
  const payload={Enabled,Limit};
  if(file){
    if(file.size>3500||!file.name.toLowerCase().endsWith('.lpr'))throw Error('请选择有效的 .lpr 文件。');
    try{payload.Link=JSON.parse(await file.text());}catch{throw Error('无法读取绑定文件。');}
  }
  if(!confirm(Enabled?'确认仅向已有配对设备提供远程播放？流量将经过中转服务器。':'确认仅在家庭网络内播放？'))return;
  await api('relay',payload);
  clearProbe();
  await relayStatus(true);
  clearTimeout(relayTimer);
  relayTimer=setTimeout(()=>{if(!$('home').hidden)relayStatus().catch(()=>{});},6500);
  return '已保存。连接状态将在几秒后更新。';
});
let feedbackTimer;
function message(value, ok=false) {
  clearTimeout(feedbackTimer);
  $('feedback').textContent = value;
  $('feedback').hidden = !value;
  $('feedback').className = ok ? 'ok' : '';
  if(value && value!=='正在处理…')feedbackTimer=setTimeout(()=>{$('feedback').hidden=true;},ok?4500:9000);
}
function login(change=false, initial=false) {
  clearTimeout(relayTimer);
  connecting=enabled=false;
  $('linkFile').value='';
  $('saveRelay').disabled=true;
  mediaEpoch++;
  window.mediaConsole.reset();
  $('file').value=$('movieSize').value=$('movieTime').value='';
  clearProbe();
  changing=change;
  $('home').hidden=true;
  $('login').hidden=false;
  $('passwordFields').hidden=!change;
  $('next').required=$('again').required=change;
  $('authBack').hidden=!change||initial;
  $('welcome').textContent=change ? '设置管理密码' : '登录服务器';
  $('passLabel').textContent=initial ? '安装时的首次密码' : '管理密码';
  $('hint').textContent=initial ? '请设置自己的密码，保存后首次密码立即失效。'
    : change ? '请勿与 Samba 共享密码相同。' : '首次登录请使用安装时显示的密码。';
  $('enter').textContent=change ? '保存并进入' : '登录';
  if (!initial) $('auth').reset();
  $('secret').value='';
  $('watchCode').value=$('watchHint').textContent='';
  $('computerCode').value=$('pairHint').textContent='';
  $('computerName').value='公司电脑';
  moveInfo=null;moveRequest++;relayOnline=false;
  $('moveAlias').value='';
  $('moveFingerprint').textContent='';
  $('moveScanHint').textContent='';
  moveCfgVersion=0;moveWasEnabled=false;moveLastScope='.';
}
async function api(op, data={}) {
  const headers={'X-LitePlay':'1'};
  const method=op==='session'?'GET':'POST';
  if (!(data instanceof File)) headers['Content-Type']='application/json';
  const res=await fetch('/host/'+op,{method,headers,cache:'no-store',
    body:method==='GET'?undefined:data instanceof File?data:JSON.stringify(data)});
  if (res.status===401 && op!=='login' && op!=='password') {
    login();
    if (op==='session') return null;
    throw Error('请重新登录。');
  }
  if (!res.ok) throw Error(({400:'请检查输入，新密码须与原密码不同。',401:'密码错误或已过期，请重试。',
      403:'请从安装时的管理地址打开页面。',413:'请选择不超过 48 MiB 的升级包。',
      429:'尝试次数过多，请一分钟后再试。',503:'服务尚未就绪或正在执行其他操作，请稍后刷新。'})[res.status] || '请求未完成。');
  if (res.status===204 || op==='media') return null;
  const result=await res.json();
  if (result.error) throw Error(result.error);
  return result;
}
function busy(fn) {
  return async e=>{
    if(e) e.preventDefault();
    if(pending) return;
    pending=true; message('正在处理…',true);
    document.querySelector('main').inert=true;
    try {
      const text=await fn();
      message(text,true);
    } catch(err) {
      if (!$('home').hidden) {
        try { render(await api('status')); } catch {}
      }
      message(err instanceof TypeError?'连接中断，请稍后刷新。':err.message);
    } finally {
      pending=false;
      document.querySelector('main').inert=false;
    }
  };
}
function badge(id,text,active) {
  $(id).textContent=text;
  $(id).classList.toggle('off',!active);
}
function render(s) {
  if($('saveRelay').disabled)relayStatus(true).catch(()=>badge('relayState','读取失败',false));
  state=s;
  moveRequest++;moveInfo=null;moveGuide(null);
  $('login').hidden=true;
  $('home').hidden=false;
  $('auth').reset();
  $('hostAddress').textContent=s.ip;
  $('headline').textContent=s.running?'播放服务连接中断':s.mounted?'播放服务已停止':'连接媒体硬盘';
  $('summary').textContent=s.running?'点击刷新重新连接。':s.mounted?'请重启播放服务，或检查下方提示。':'选择 USB 分区并挂载，之后开机会自动恢复。';

  $('player').hidden=!s.running;
  $('player').href='http://'+s.ip+':8080/';
  $('notice').hidden=!s.notice;
  $('notice').textContent=s.notice;
  const disks=$('disks');
  disks.replaceChildren();
  for(const d of s.disks) {
    const text=(d.label||'USB')+' · '+(d.size/1e9).toFixed(1)+' GB · '+d.fs.toUpperCase()+' · '+d.uuid.slice(-4);
    disks.add(new Option(text,d.uuid,false,d.uuid===s.uuid));
  }
  if (!s.disks.length) disks.add(new Option('未发现可用的 USB 分区',''));
  disks.disabled=s.mounted||!s.disks.length;
  $('mount').hidden=s.mounted;
  $('mount').disabled=!s.disks.length;
  $('unmount').hidden=!s.mounted;
  $('mountHint').textContent=s.mounted?'播放器只读。换盘前请停止传输并卸载，卸载会取消自动挂载和共享。'
    :'支持 EXT4 和 NTFS。已在其他位置挂载的硬盘不会列出。插入硬盘后点击刷新。';
  badge('mountState',s.mounted?'已挂载 · 只读':'未挂载',s.mounted);
  $('mode').value=s.mode;
  $('scope').value=s.share;
  for(const id of ['mode','scope','restart','secret','smbpassword']) $(id).disabled=!s.mounted;
  badge('sharing',s.share==='off'?'未开启':s.share==='whole'?'整盘读写':'Media 读写',s.share!=='off');
  $('shareHint').textContent=s.share==='off'?'只允许家庭网段 '+s.network+' 的设备访问。请先保存独立密码，再开启共享。'
    :'Windows　\\\\'+s.ip+'\\Media　　用户名　liteplay-smb';
  $('secretLabel').textContent=s.password?'修改共享密码':'首次设置共享密码';
  $('secret').value='';
  $('version').textContent='版本 '+s.version;
  $('rollback').hidden=!s.previous;
  $('rollback').textContent='回退到 '+s.previous;
  controls();
  navigate();
  connectMedia();
}
function controls() {
  $('share').textContent=state.share!=='off'&&$('scope').value===state.share?'重新应用共享':'应用共享';
  $('scanmode').disabled=!state.mounted||$('mode').value===state.mode;
  $('share').disabled=!state.mounted||($('scope').value==='off'&&state.share==='off')||
    ($('scope').value!=='off'&&!state.password);
}
$('mode').onchange=$('scope').onchange=controls;
async function openHome(session) {
  if (session) {
    if(session.initial) login(true,true);
    else render(await api('status'));
  }
}
$('auth').onsubmit=busy(async()=>{
  if(changing && $('next').value!==$('again').value) throw Error('两次输入的新密码不一致。');
  await openHome(await api(changing?'password':'login',{password:$('pass').value,next:$('next').value}));
});
$('authBack').onclick=$('refresh').onclick=busy(async()=>{
  render(await api('status'));
  await relayStatus();
  await moveStatus();
});
$('account').onclick=()=>{message('');login(true);};
$('signOut').onclick=$('logout').onclick=busy(async()=>{await api('logout');login();});
function bind(op,prompt,values=()=>({})) {
  $(op).onclick=busy(async()=>{
    const data={uuid:state.uuid,...values()};
    if (prompt&&!confirm(prompt(data))) return;
    render(await api(op,data));
    return '设置已生效。';
  });
}
bind('mount',()=> '确认使用 '+$('disks').selectedOptions[0].text+' 作为媒体盘？整盘模式会扫描整个分区。',()=>({uuid:$('disks').value}));
bind('unmount',()=> '确认暂停播放、关闭共享并卸载？重新挂载后需要再次开启共享。');
bind('restart',()=> '确认重启播放服务？正在播放的设备会短暂断开。');
bind('scanmode',()=> '应用后将重启播放服务。整盘模式会向已配对设备开放全盘媒体。',()=>({mode:$('mode').value}));
bind('share',({mode})=>mode==='off'?'确认关闭本机 LitePlay 共享并重启播放服务？':
  '确认允许 '+state.network+' 内的 liteplay-smb 用户读写、删除'+(mode==='whole'?'整个分区中的所有文件':' Media 目录中的文件')+'？会更新 Samba 配置、启动共享服务并重启播放服务。',()=>({mode:$('scope').value}));
bind('smbpassword',()=> '确认保存 liteplay-smb 独立密码？已连接的电脑可能需要重新登录。',()=>{
  const secret=$('secret').value;
  if([...secret].length<12) throw Error('共享密码至少需要 12 位。');
  return {secret};
});
for (const op of ['update','rollback']) {
  $(op).onclick=busy(async()=>{
    const file=$('file').files[0];
    if(op==='update'&&(!file||!file.name.toLowerCase().endsWith('.lpu')||file.size>48*1024*1024)) throw Error('请选择不超过 48 MiB 的 .lpu 文件。');
    if(!confirm('确认'+(op==='update'?'安装 '+file.name:'回退到 '+state.previous)+'？请先停止播放和传输。')) return;
    await api(op,op==='update'?file:{});
    setTimeout(()=>location.reload(),12000);
    return '服务正在重启，页面将在 12 秒后刷新。如暂时无法连接，请稍后刷新并核对版本号。';
  });
}
// ===== 视频搬移（E3）。管理操作经 /admin/api/move-*，沿用同一会话与防跨站检查。
// 界面永不回显长期密钥与一次性秘密；绑定文件只作为下载交给管理员。
let moveCfgVersion=0, moveWasEnabled=false, moveLastScope='.';
const gb=b=>(b/1e9).toFixed(2);
const moveTime=ms=>ms?new Date(ms).toLocaleString('zh-CN',{hour12:false}):'从未';
const moveStateLabel=s=>({queued:'排队',transferring:'收取中',paused:'已暂停',verifying:'校验中',publishing:'发布中',committed:'已完成',cancelled:'已取消',failed:'失败',review:'待复核'}[s]||s);
const moveFileLabel=s=>({pending:'等待',receiving:'收取中',sealed:'已收齐',verified:'已校验',published:'已发布',conflict:'同名冲突',failed:'失败',review:'待复核'}[s]||s);
const moveShort=id=>id.length>8?id.slice(0,8)+'…':id;
async function moveApi(op,data){
  const method=op==='move-status'?'GET':'POST';
  const headers={'X-LitePlay':'1'};
  if(method==='POST')headers['Content-Type']='application/json';
  const res=await fetch('/admin/api/'+op,{method,headers,cache:'no-store',body:method==='POST'?JSON.stringify(data||{}):undefined});
  if(res.status===401)throw Error('管理会话未就绪，请刷新页面。');
  if(res.status===404)return null;
  if(!res.ok)throw Error(({400:'请检查搬移设置。',403:'请从管理地址打开页面。',409:'设置或连接已变化，请刷新后再试。',410:'没有找到此配对码。请保持 Windows 在线，核对号码或重新获取。',503:'服务暂不可用，请稍后重试。'})[res.status]||'搬移操作未完成。');
  if(res.status===204)return null;
  return res.json();
}
function moveRow(text,meta){
  const row=document.createElement('div');row.className='moveRow';
  const head=document.createElement('div');head.textContent=text;row.appendChild(head);
  if(meta){const m=document.createElement('div');m.className='moveMeta';m.textContent=meta;row.appendChild(m);}
  return row;
}
function moveButton(row,label,attrs){
  let bar=row.querySelector('.formButtons');
  if(!bar){bar=document.createElement('div');bar.className='formButtons';row.appendChild(bar);}
  const b=document.createElement('button');b.type='button';b.textContent=label;
  for(const k in attrs)b.dataset[k]=attrs[k];
  bar.appendChild(b);return b;
}
function moveEmpty(box,text){const p=document.createElement('p');p.className='moveEmpty';p.textContent=text;box.replaceChildren(p);}
let moveInfo=null, relayOnline=false, moveRequest=0;
function moveGuide(info){
  const active=!!info?.enabled;
  const hasPC=info?.devices?.some(d=>!d.revokedAt);
  const fix=$('moveFix');
  let action, text, link;
  if(!state?.mounted){text='先接入并挂载媒体硬盘。';action='选择媒体硬盘';link='disk';}
  else if(!state.running){text='开启播放服务后才能连接电脑。';action='前往系统设置';link='settings';}
  else if(state.share==='off'){text='选择电脑可以写入的文件夹。首次使用需先设置共享密码。';action='配置文件共享';link='samba';}
  else if(!info){text='接收助手未运行。升级后请在文件共享页重新应用原来的范围。';action='检查文件共享';link='samba';}
  else if(!info.writable){text='当前硬盘不可写。请检查挂载和共享配置。';action='检查文件共享';link='samba';}
  else if(!info.relayBound||!enabled||!relayOnline){text='通过中转从外面连接家里的硬盘。请先确认远程播放显示「中转在线」。';action='检查远程播放';link='remote';}
  else if(!active){
    const scope=info.settings.scope;
    const where=scope&&scope!=='.'?scope:state.share==='whole'?'整个媒体分区':'Media 文件夹';
    text='允许已配对的电脑写入'+where+'。'+(info.settings.quotaGB?'月额度 '+info.settings.quotaGB+' GB。':'首次快速开启将设置每月 10 GB 额度。')+'可在下方调整接收设置。';
  }else text=hasPC?'已配对的电脑可直接传输视频，重启后无需重新配对。':'添加 Windows 电脑，一次配对即可看片和传文件。';
  $('moveNote').textContent=text;
  fix.hidden=!action;
  if(action){fix.textContent=action;fix.href='#'+link;}
  $('quickEnable').hidden=!!action||active;
  $('stopMove').hidden=!active;
  const approved=!!$('pairHint').textContent;
  $('showPair').hidden=!!action||!active||(!hasPC&&!approved)||!!$('computerCode').value;
  $('computers').hidden=!info?.devices?.length;
  $('savedPrint').textContent=info?.fingerprint?'家庭指纹  '+info.fingerprint:'';
  $('pairBox').hidden=!!action||!active||approved||(hasPC&&!$('computerCode').value);
  $('moveOptions').hidden=$('moveRecords').hidden=$('legacyBind').hidden=!info;
}
$('showPair').onclick=()=>{$('pairHint').textContent='';$('pairBox').hidden=false;$('showPair').hidden=true;$('computerCode').focus();};
$('quickEnable').onclick=busy(async()=>{
  if(!moveInfo||!confirm($('moveNote').textContent+' 确认开启接收？'))return;
  const options={enabled:true,configVersion:moveCfgVersion};
  if(!moveInfo.settings.quotaGB)options.quotaGB=10;
  await moveApi('move-settings',options);
  await moveStatus();
  return '已开启接收。现在可以添加电脑。';
});
$('approvePlayer').onclick=busy(async()=>{
  const code=$('watchCode').value.replace(/\s/g,'');
  const name=$('watchName').value.trim();
  if(!/^\d{8}$/.test(code)||!name||[...name].length>32)throw Error('请输入电脑显示的 8 位播放码和设备名称。');
  if(!confirm('允许「'+name+'」浏览媒体库、播放和更新进度？请确认播放码来自自己的电脑。'))return;
  $('watchHint').textContent='';
  const result=await moveApi('approve-player',{code,name});
  if(!result?.fingerprint)throw Error('请检查家庭端版本和中转状态。');
  $('watchCode').value='';
  $('watchHint').textContent='家庭指纹  '+result.fingerprint+'。请在电脑上核对后确认。';
  window.mediaConsole.load().catch(()=>{});
  return '已允许播放，可在设备列表撤销。';
});
$('approveComputer').onclick=busy(async()=>{
  const pairCode=$('computerCode').value.replace(/\s/g,'');
  const alias=$('computerName').value.trim();
  if(!/^\d{8}$/.test(pairCode))throw Error('请输入 Windows 显示的 8 位配对码。');
  if(!alias||[...alias].length>32)throw Error('请填写电脑名称。');
  if(!confirm('允许「'+alias+'」浏览媒体库、播放视频和向授权目录添加视频？请只输入自己电脑显示的配对码。'))return;
  $('pairHint').textContent='';
  const result=await moveApi('move-desktop',{pairCode,alias,configVersion:moveCfgVersion});
  if(!result?.fingerprint)throw Error('未连接到接收助手，请检查文件共享。');
  $('computerCode').value='';
  $('pairHint').textContent='家庭指纹  '+result.fingerprint+'。在 Windows 上核对一次并确认连接，不用再输入配对码。';
  $('pairBox').hidden=true;
  $('showPair').hidden=false;
  return '已批准，等待 Windows 确认。';
});
async function moveStatus(){
  const serial=++moveRequest;
  try{
    const info=await moveApi('move-status');
    if(serial!==moveRequest)return;
    moveInfo=info;
    moveGuide(info);
    const controls=['moveEnabled','moveScope','moveMbps','moveQuota','movePriority','saveMove','stopMove','moveAlias','moveBind','moveScan'];
    if(!info){
      badge('moveState','未运行',false);
      $('moveDeps').replaceChildren();
      $('moveUsage').textContent='';
      for(const id of controls)$(id).disabled=true;
      moveEmpty($('moveEnrollments'),'接收助手未运行。');moveEmpty($('moveDevices'),'接收助手未运行。');
      moveEmpty($('moveBatches'),'接收助手未运行。');moveEmpty($('moveStaging'),'接收助手未运行。');
      return;
    }
    for(const id of controls)$(id).disabled=false;
    moveCfgVersion=info.settings.configVersion;
    moveWasEnabled=info.enabled;moveLastScope=info.settings.scope||'.';
    badge('moveState',info.enabled?'已开启':'已关闭',info.enabled);
    const deps=[['播放服务在线',connected],['媒体盘已挂载',!!(state&&state.mounted)],['文件共享已开启',!!(state&&state.share!=='off')],['中转已绑定',info.relayBound],['目标卷可写',info.writable]];
    $('moveDeps').replaceChildren(...deps.map(([name,ok])=>{const li=document.createElement('li');li.className=ok?'ok':'bad';li.textContent=(ok?'✓ ':'✗ ')+name;return li;}));
    $('moveEnabled').checked=info.enabled;
    const scope=info.settings.scope||'.';
    if(![...$('moveScope').options].some(o=>o.value===scope))$('moveScope').add(new Option(scope,scope));
    $('moveScope').value=scope;
    $('moveMbps').value=String(info.settings.maxMbps||5);
    $('moveQuota').value=String(info.settings.quotaGB||0);
    $('movePriority').checked=info.settings.playbackPriority;
    const q=info.quota;
    $('moveUsage').textContent='本月搬移已用 '+gb(q.used)+' GB'+(q.reserved>0?'（在途预留 '+gb(q.reserved)+' GB）':'')+'，额度 '+(q.limit>0?gb(q.limit)+' GB':'不限')+'。目标卷剩余 '+gb(info.freeBytes)+' GB。额度与每月播放上限分开计算。';
    // 待兑换（只显示别名与有效期，不显示秘密）。
    const pending=(info.enrollments||[]).filter(e=>!e.consumed&&e.expires>Date.now());
    if(!pending.length)moveEmpty($('moveEnrollments'),'暂无待兑换的绑定。');
    else{
      $('moveEnrollments').replaceChildren(...pending.map(e=>{
        const row=moveRow(e.alias,'有效至 '+moveTime(e.expires));
        moveButton(row,'作废',{enrollment:e.id});
        return row;
      }));
    }
    // 已绑定设备（别名、绑定时间、最后在线；撤销独立于播放设备）。
    const devs=info.devices||[];
    if(!devs.length)moveEmpty($('moveDevices'),'暂无已绑定的 Windows 设备。');
    else{
      $('moveDevices').replaceChildren(...devs.map(d=>{
        const row=moveRow(d.alias+(d.revokedAt?'（已撤销）':''),'绑定于 '+moveTime(d.enrolledAt)+' · 最后在线 '+moveTime(d.lastSeen));
        if(!d.revokedAt)moveButton(row,'撤销',{device:d.id});
        return row;
      }));
    }
    renderMoveBatches(info.batches||[]);
    renderMoveStaging(info.batches||[],info.stagingBytes);
 }catch{
    if(serial!==moveRequest)return;
    moveInfo=null;moveGuide(null);
    badge('moveState','读取失败',false);
  }
}
function renderMoveBatches(batches){
  const box=$('moveBatches');
  if(!batches.length){moveEmpty(box,'暂无接收批次。');return;}
  box.replaceChildren(...batches.map(b=>{
    const row=moveRow((b.mode==='move'?'搬移 ':'复制 ')+moveShort(b.id)+' · '+moveStateLabel(b.state),
      (b.deviceAlias||'未知设备')+' · 已发布 '+b.published+'/'+b.files+' 个 · 累计接收 '+gb(b.durableBytes)+' / '+gb(b.totalBytes)+' GB'+
      (['cancelled','failed'].includes(b.state)&&!b.stagingBytes?' · 无暂存占用':'')+
      (b.mode==='move'?' · Windows 已清理 '+b.cleanup.deleted+' 保留 '+b.cleanup.retained+' 未知 '+b.cleanup.unknown:'')+
      (b.error?' · '+b.error:''));
    moveButton(row,'展开详情',{batch:b.id});
    const detail=document.createElement('div');detail.className='moveDetail';detail.hidden=true;row.appendChild(detail);
    return row;
  }));
}
function stagingSize(bytes){
  if(bytes>=2**30)return (bytes/2**30).toFixed(2)+' GB';
  if(bytes>=2**20)return (bytes/2**20).toFixed(1)+' MB';
  if(bytes>=1024)return (bytes/1024).toFixed(1)+' KB';
  return bytes+' B';
}
function renderMoveStaging(batches,total){
  const box=$('moveStaging');
  $('moveStagingUsage').textContent='暂存占用 '+stagingSize(total??batches.reduce((n,b)=>n+b.stagingBytes,0));
  const rows=batches.filter(b=>b.stagingBytes>0||b.protectBytes>0);
  if(!rows.length){moveEmpty(box,'没有需要清理的暂存。');return;}
  box.replaceChildren(...rows.map(b=>{
    const note=b.state==='paused'?'已暂停，保留断点':b.state==='cancelled'?'等待自动清理':
      b.stagingExpires?'若无新进度，将于 '+moveTime(b.stagingExpires)+' 后清理':'';
    const row=moveRow(moveShort(b.id)+' · '+(b.deviceAlias||'未知设备')+' · '+moveStateLabel(b.state),
      '暂存 '+stagingSize(b.stagingBytes)+(b.protectBytes>0?' · 保护副本 '+stagingSize(b.protectBytes):'')+(note?' · '+note:''));
    if(b.stagingBytes>0&&['failed','cancelled'].includes(b.state))moveButton(row,'清理暂存',{batch:b.id,action:'cleanup-staging'});
    if(b.protectBytes>0)moveButton(row,'释放保护副本',{batch:b.id,action:'release-protect'});
    return row;
  }));
}
$('saveMove').onclick=busy(async()=>{
  const quota=Number($('moveQuota').value);
  if(!Number.isInteger(quota)||quota<0||quota>100000)throw Error('搬移额度应为 0 到 100000 的整数 GB。');
  const enabled=$('moveEnabled').checked,scope=$('moveScope').value;
  if(enabled&&!moveWasEnabled&&!confirm('确认开启视频搬移？仅已绑定的 Windows 电脑可以写入所选范围，播放不受影响。'))return;
  if(scope!==moveLastScope&&!confirm('更改搬入范围会使旧绑定授权与未完成的清理许可失效，旧任务不会写进新范围。确认更改？'))return;
  await moveApi('move-settings',{enabled,scope,maxMbps:Number($('moveMbps').value),quotaGB:quota,playbackPriority:$('movePriority').checked,configVersion:moveCfgVersion});
  await moveStatus();
  return '搬移设置已保存。';
});
$('stopMove').onclick=busy(async()=>{
  if(!confirm('确认停止接收？新请求将被拒绝，进行中的批次停在已确认的分块边界，已发布文件保留。'))return;
  await moveApi('move-settings',{enabled:false,configVersion:moveCfgVersion});
  await moveStatus();
  $('pairHint').textContent=$('computerCode').value='';
  return '已停止接收搬移。';
});
$('moveBind').onclick=busy(async()=>{
  $('moveFingerprint').textContent='';
  const alias=$('moveAlias').value.trim();
  if(!alias||[...alias].length>32)throw Error('设备别名需 1 至 32 个字符。');
  const res=await fetch('/admin/api/move-enroll',{method:'POST',headers:{'X-LitePlay':'1','Content-Type':'application/json'},cache:'no-store',body:JSON.stringify({alias,scope:$('moveScope').value})});
  if(res.status===401)throw Error('管理会话未就绪，请刷新页面。');
  if(res.status===409)throw Error('请先完成中转绑定，再签发搬移绑定文件。');
  if(!res.ok)throw Error('签发失败，请刷新后重试。');
  const blob=await res.blob();
  const {fingerprint}=JSON.parse(await blob.text());
  if(!/^[0-9A-F]{4}(?:-[0-9A-F]{4}){3}$/.test(fingerprint))throw Error('绑定文件不完整，请重新生成。');
  $('moveFingerprint').textContent='本次签发的证书短指纹为 '+fingerprint+'。请在 Windows 上逐组核对后再兑换。';
  const url=URL.createObjectURL(blob);
  const a=document.createElement('a');a.href=url;a.download='liteplay-binding.lpmove';document.body.appendChild(a);a.click();a.remove();
  setTimeout(()=>URL.revokeObjectURL(url),5000);
  await moveStatus();
  return '绑定文件已下载，10 分钟内有效。请通过已获准的安全方式带到 Windows，不要放入聊天、截图或日志。';
});
$('moveScan').onclick=busy(async()=>{
  await moveApi('scan',{});
  $('moveScanHint').textContent='统计刷新已触发。正式发布后的文件按现有目录规则可见；扫描失败不会影响已发布视频，也不需要重传。';
  return '媒体库统计刷新中。';
});
$('moveEnrollments').addEventListener('click',e=>{
  const b=e.target.closest('button[data-enrollment]');if(!b)return;
  busy(async()=>{
    if(!confirm('确认作废这份未兑换的绑定？作废后不可恢复。'))return;
    await moveApi('move-revoke',{enrollment:b.dataset.enrollment});
    await moveStatus();
    return '绑定已作废。';
  })();
});
$('moveDevices').addEventListener('click',e=>{
  const b=e.target.closest('button[data-device]');if(!b)return;
  busy(async()=>{
    if(!confirm('确认撤销这台 Windows 设备的搬移凭据？不影响正常播放设备。'))return;
    await moveApi('move-revoke',{device:b.dataset.device});
    await moveStatus();
    return '设备搬移凭据已撤销。';
  })();
});
$('moveBatches').addEventListener('click',e=>{
  const b=e.target.closest('button[data-batch]');if(!b)return;
  busy(async()=>{
    const row=b.closest('.moveRow'),detail=row.querySelector('.moveDetail');
    if(!detail.hidden){detail.hidden=true;b.textContent='展开详情';return;}
    const d=await moveApi('move-batch',{batch:b.dataset.batch});
    if(!d||!d.batch)throw Error('批次不存在或已清理。');
    detail.replaceChildren();
    const p=document.createElement('p');p.className='moveMeta';
    p.textContent='目标目录：'+(d.batch.dirPath==='.'?'授权根目录':d.batch.dirPath);
    detail.appendChild(p);
    for(const f of d.batch.files){
      const li=document.createElement('div');li.className='moveFile';
      li.textContent=f.name+' · '+gb(f.size)+' GB · '+moveFileLabel(f.state)+' · 已持久化 '+gb(f.durable)+' GB';
      detail.appendChild(li);
    }
    detail.hidden=false;b.textContent='收起';
  })();
});
$('moveStaging').addEventListener('click',e=>{
  const b=e.target.closest('button[data-action]');if(!b)return;
  busy(async()=>{
    const action=b.dataset.action,batch=b.dataset.batch;
    const prompt=action==='cleanup-staging'?
      '确认清理该批次的未提交暂存？只删除归属可证的暂存文件，不触碰已发布文件。':
      '确认释放已过保留期的保护副本？仅释放已完成对账且再验无误的副本，释放后不可再用于恢复。';
    if(!confirm(prompt))return;
    const r=await moveApi('move-maintenance',{batch,action});
    await moveStatus();
    return action==='cleanup-staging'?'暂存已清理。':'已释放 '+((r&&r.released)||0)+' 份保护副本。';
  })();
});
let recycleVersion=0;
async function refreshRecycle(trash){
  const version=++recycleVersion;
  const empty=(text)=>{moveEmpty($('trashGrants'),text);moveEmpty($('recycleItems'),text);};
  try{
    const res=await fetch('/admin/api/recycle',{method:trash?'POST':'GET',cache:'no-store',
      headers:{'X-LitePlay':'1','Content-Type':'application/json'},body:trash?JSON.stringify({trash}):undefined});
    if(!res.ok)throw Error(res.status===409?'无法恢复。请确认原目录仍存在、可写且没有同名文件。':'请检查服务和文件共享状态。');
    const data=await res.json();
    if(version!==recycleVersion||$('home').hidden)return;
    const tip='请在文件共享页开启可写共享，或重新应用原共享范围。';
    $('trashGrants').replaceChildren(...data.devices.map(d=>{
      const granted=!!data.grants[d.id];
      const row=moveRow(d.name+' · #'+d.id,granted?'允许移入回收站':'不能删除视频');
      const b=moveButton(row,granted?'关闭删除权限':'允许删除',{});
      b.disabled=!granted&&!data.available;
      b.onclick=busy(async()=>{
        if(!granted&&!confirm('允许「'+d.name+'」在局域网和远程将视频移入回收站？7 天后会永久删除。'))return;
        await refreshRecycle({action:granted?'deny':'grant',device:d.id});
        return '已更新权限，请在客户端刷新媒体库。';
      });
      return row;
    }));
    if(!data.devices.length)moveEmpty($('trashGrants'),'请先配对设备。');
    if(!data.available)$('trashGrants').prepend(tip);
    $('recycleCount').textContent=data.items.length+' 部';
    $('recycleItems').replaceChildren(...data.items.map(v=>{
      const row=moveRow(v.name,encGB(v.size)+' · '+new Date(v.expires).toLocaleString('zh-CN',{hour12:false})+' 到期');
      const b=moveButton(row,'恢复',{});
      b.disabled=!data.available;
      b.onclick=busy(async()=>{
        if(!confirm('将「'+v.name+'」恢复到原目录？'))return;
        await refreshRecycle({action:'restore',token:v.token});
        return '已恢复，请在客户端刷新媒体库。';
      });
      return row;
    }));
    if(!data.items.length)moveEmpty($('recycleItems'),'回收站为空。');
    if(!data.available)$('recycleItems').prepend(tip);
  }catch(e){
    if(trash)throw e;
    if(version===recycleVersion)empty('回收站未就绪，请检查播放服务。');
  }
}
$('reloadRecycle').onclick=()=>refreshRecycle();
let encConfig, encSerial=0, encTimer;
const encGB=n=>(n/1e9).toFixed(1)+' GB';
const encStates={checking:'正在检查',encoding:'转码中',ready:'已完成',queued:'排队中',skipped:'已跳过',space:'等待空间',failed:'失败',removed:'已清理'};
function estimateCopy(){
  const rate=Number($('encRate').value);
  $('encEstimate').textContent='按当前码率，2 小时影片约占 '+(rate*.9).toFixed(1)+' GB。';
}
$('encRate').oninput=estimateCopy;
function showEncode(data){
  const {config:c,counts:n,active,jobs}=data;
  const blocked=c.paused||data.busy;
  const label=!data.writable?'等待硬盘':!data.enabledTools?'缺少工具':!c.enabled?'未开启':c.paused?'已暂停':data.busy?'播放或传输优先':active?'处理中':n.space?'空间不足':'已开启';
  badge('encBadge',label,c.enabled&&!blocked&&data.enabledTools);
  $('encNotice').textContent=!data.writable?'请在「文件共享」开启可写共享，或重新应用原共享范围。不会向系统卡写入新副本。':data.note||(!data.enabledTools?'需要 FFmpeg 和 ffprobe，安装后即可开始。':
    !c.enabled?'开启后每 3 分钟扫描一次媒体库，自动处理高码率影片。':
    c.paused?'队列已暂停，继续后从暂停位置处理。':data.busy?'正在为播放或搬移让出资源，空闲后自动继续。':
    '空闲时逐个处理，最高 '+c.height+'p · '+c.kbps/1000+' Mbps。');
  $('encInstall').hidden=data.enabledTools;
  $('encToggle').disabled=!c.enabled&&(!data.enabledTools||!data.writable);
  $('encToggle').textContent=c.enabled?'关闭自动转码':'开启自动转码';
  $('encScan').hidden=$('encPause').hidden=!c.enabled;
  $('encPause').textContent=c.paused?'继续转码':'暂停';
  $('encRetry').hidden=!c.enabled||!(n.failed||n.space||jobs.some(j=>j.state==='ready'&&!j.disk&&j.reason));
  $('encClear').disabled=!!active||!n.ready;
  $('encSave').disabled=!!active;
  $('encCounts').textContent=(n.ready||0)+' / '+(n.queued||0);
  $('encUsage').textContent=encGB(data.used);
  $('encSpace').textContent=data.writable?encGB(data.free):'不可写';
  if(JSON.stringify(encConfig)!==JSON.stringify(c)){
    $('encHeight').value=c.height;$('encRate').value=c.kbps/1000;
    $('encLimit').value=c.limit;$('encReserve').value=c.reserve;estimateCopy();
  }
  encConfig=c;
  const current=jobs.find(j=>j.key===active);
  $('encProgress').hidden=!current;
  if(current){
    $('encName').textContent=current.name;
    $('encBar').value=data.percent;
    $('encTime').textContent=data.percent+'% · '+(blocked?'暂停中':data.eta?'约剩 '+Math.ceil(data.eta/60)+' 分钟':'估算时间中');
  }
  $('encStats').textContent='共 '+data.total+' 部 · 跳过 '+(n.skipped||0)+' · 失败 '+(n.failed||0)+' · 等待空间 '+(n.space||0)+(jobs.length<data.total?' · 显示前 100 项':'');
  const rows=jobs.map(j=>moveRow(j.name,[j.key===active&&blocked?'已暂停':encStates[j.state],j.reason,
    j.size?j.height+'p · '+encGB(j.size)+(j.disk?' · 移动硬盘':' · 系统卡待迁移'):'',j.encoder==='libx264'?'软件编码':j.encoder==='h264_v4l2m2m'?'硬件编码':''].filter(Boolean).join(' · ')));
  jobs.forEach((job,i)=>{
    if(job.state==='ready')moveButton(rows[i],'清理副本',{key:job.key,action:'clean'});
    if(c.enabled&&job.state==='removed')moveButton(rows[i],'重新生成',{key:job.key,action:'retry'});
  });
  $('encJobs').replaceChildren(...rows);
}
$('encJobs').onclick=e=>{
  const button=e.target.closest('button[data-key]');
  if(!button)return;
  const {action,key}=button.dataset;
  if(action==='clean'&&!confirm('删除这一份流畅版？原片会保留，之后可手动重新生成。'))return;
  busy(async()=>{await pollEncode(action,undefined,key);return action==='clean'?'已清理副本。':'已加入转码队列。';})();
};
async function pollEncode(action,config,key){
  clearTimeout(encTimer);
  const ticket=++encSerial;
  try{
    const res=await fetch('/admin/api/transcode',{method:action?'POST':'GET',cache:'no-store',
      headers:{'X-LitePlay':'1','Content-Type':'application/json'},
      body:action?JSON.stringify({encode:{action,config,key}}):undefined});
    if(!res.ok)throw Error(res.status===409?'请等待当前任务和播放结束。':res.status===400?'请检查码率和空间设置。':'转码服务未就绪，请检查媒体盘和服务状态。');
    const data=await res.json();
    if(ticket!==encSerial)return;
    showEncode(data);
    if(!data.enabledTools){
      const tool=await api('ffmpeg-status');
      $('encInstall').disabled=tool.state==='installing';
      if(tool.state==='installing')$('encNotice').textContent='正在通过系统软件源安装 FFmpeg…';
      if(tool.state==='failed')$('encNotice').textContent='安装失败，请检查树莓派网络和软件源后重试。';
    }
  }catch(err){
    $('encNotice').textContent=err.message;
    if(action)throw err;
  }finally{
    if(ticket===encSerial&&location.hash==='#transcode'&&!$('home').hidden)encTimer=setTimeout(()=>pollEncode(),4000);
  }
}
$('encInstall').onclick=busy(async()=>{
  if(!confirm('通过树莓派系统软件源安装 FFmpeg 及所需依赖？'))return;
  await api('ffmpeg-install',{mode:'confirm'});await pollEncode();
  return '请等待安装完成。';
});
$('encToggle').onclick=busy(async()=>{
  if(encConfig.enabled&&!confirm('停止当前任务并关闭自动转码？已完成的副本仍可播放。'))return;
  await pollEncode('save',{...encConfig,enabled:!encConfig.enabled,paused:false});
  return encConfig.enabled?'已开启自动转码。':'已关闭自动转码。';
});
$('encSave').onclick=busy(async()=>{
  for(const field of ['encRate','encReserve','encLimit'])if(!$(field).value||!$(field).reportValidity())throw Error('请检查参数。');
  await pollEncode('save',{...encConfig,height:+$('encHeight').value,kbps:Math.round($('encRate').value*1000),limit:+$('encLimit').value,reserve:+$('encReserve').value});
  return '设置已保存，已完成的副本将保留。';
});
$('encPause').onclick=busy(async()=>{await pollEncode(encConfig.paused?'resume':'pause');return '已更新队列。';});
$('encScan').onclick=busy(async()=>{await pollEncode('scan');return '已安排扫描，当前任务结束后执行。';});
$('encRetry').onclick=busy(async()=>{await pollEncode('retry');return '已安排重试。';});
$('encClear').onclick=busy(async()=>{
  if(!confirm('关闭自动转码并删除全部流畅版？原片和观看进度都会保留。'))return;
  await pollEncode('clean');return '已清理全部流畅版。';
});
window.addEventListener('pageshow',e=>{if(e.persisted)location.reload();});
busy(async()=>openHome(await api('session')))();
})();

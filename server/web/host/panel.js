'use strict';
(() => {
const $ = id => document.getElementById(id);
let state, pending = false, changing = false;
let bound=false,relayTimer, connected=false, connecting=false, enabled=false, capacity=0, mediaEpoch=0;
const pages={overview:'服务概览',library:'媒体库',devices:'设备管理',remote:'远程播放',disk:'媒体硬盘',samba:'文件共享',settings:'系统设置'};
function navigate(){
  const hash=location.hash.slice(1);
  const page=Object.hasOwn(pages,hash)?hash:'overview';
  const system=['settings','disk','samba'].includes(page);
  for(const link of document.querySelectorAll('nav a, #systemTabs a')){
    const active=link.id==='mobileSystem'?system:link.hash==='#'+page;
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
}
window.addEventListener('hashchange',()=>{
  navigate();
  window.scrollTo(0,0);
  if(location.hash==='#remote'&&!$('home').hidden)relayStatus().catch(()=>{});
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
  const reason={disabled:'请先启用远程播放，等待几秒再刷新。',wait:'两次测速至少间隔 15 秒。',playing:'正在远程播放，请停止播放后再测。',quota:'本月剩余额度不足 4 MiB。',unreachable:'未收到测试数据。请检查连接状态和中转机 7099 端口。'};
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
  $('probe').disabled=!enabled||!connected;
  $('remoteSummary').textContent=$('relayState').textContent;
  $('relayNote').textContent=info.enabled?
    '已有设备请在家庭 Wi-Fi 下打开新版 App，从播放设置里同步远程播放。只允许一条远程视频流。':
    '只有已配对的设备可以观看。绑定文件包含私密凭据，请勿分享。';
  $('relayUsage').textContent='本月远程响应数据约 '+(info.used/1e9).toFixed(3)+' / '+info.limit+' GB，不含网络开销。'+
    (info.enabled&&!info.online?'请确认播放服务正在运行，且中转机 TCP 7099 可达。':'');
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
  $('scanmode').disabled=!state.mounted||$('mode').value===state.mode;
  $('share').disabled=!state.mounted||$('scope').value===state.share||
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
window.addEventListener('pageshow',e=>{if(e.persisted)location.reload();});
busy(async()=>openHome(await api('session')))();
})();

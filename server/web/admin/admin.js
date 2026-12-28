'use strict';

const $ = (selector) => document.querySelector(selector);
const modal = $('dialog');
const hosted = !!$('#home');
let generation = 0;
let state, loadedAt, pairing, timer, toastTimer, diskRequest = 0;
const platform = { darwin: 'macOS', linux: 'Linux', windows: 'Windows' };
const arch = { arm64: 'ARM64', amd64: 'x64' };

function text(el, value) {
  el.textContent = value;
  el.hidden = !value;
}

function toast(message) {
  clearTimeout(toastTimer);
  text($('#toast'), message);
  toastTimer = setTimeout(() => { $('#toast').hidden = true; }, 3200);
}

function reset(message) {
  generation++;
  if (modal.open) modal.close();
  state = null;
  document.dispatchEvent(new Event('admin-reset'));
  $('#query').value = '';
  $('#rows').replaceChildren();
  $('#dashboard').hidden = true;
  if (hosted) {
    document.dispatchEvent(new Event('media-disconnected'));
    return;
  }
  $('#pin').value = '';
  $('#loading').hidden = $('#logout').hidden = true;
  $('#login').hidden = false;
  text($('#auth .error'), message);
}

async function api(op, payload) {
  const epoch = generation;
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 12000);
  try {
    const res = await fetch('/admin/api/' + op, {
      method: payload ? 'POST' : 'GET',
      signal: controller.signal,
      cache: 'no-store',
      headers: {'X-LitePlay':'1', 'Content-Type':'application/json'},
      body: payload ? JSON.stringify(payload) : undefined,
    });
    if (epoch !== generation) throw new Error('');
    if (res.status === 401 && op !== 'login') {
      reset(state ? '会话已结束，请重新登录。' : '');
      if (hosted) document.dispatchEvent(new Event('media-unauthorized'));
      throw new Error('');
    }
    if (!res.ok) {
      const errors = {400:'请检查输入内容。',401:'管理码无效或已过期，请核对后重试。',403:'请从服务器地址重新打开管理中心。',
        404:['browse','select','sources'].includes(op)?'目录已不可用，请重新选择。':'设备已被撤销，请刷新列表。',
        409:op==='pair'?'请先启用局域网访问。':'已有任务运行，请稍后重试。',503:'媒体盘不可用，请检查挂载和目录权限。',
        429:'尝试次数已用完，请在服务端重新生成管理码。'};
      throw new Error(errors[res.status] || '服务器暂时无法完成操作，请稍后重试。');
    }
    if (res.status !== 204) return await res.json();
  } catch (error) {
    if (error.name === 'AbortError' || error instanceof TypeError) throw new Error('无法连接服务器，请检查网络或服务状态。');
    throw error;
  } finally { clearTimeout(timeout); }
}

async function action(button, fn) {
  button.disabled = true;
  const error = modal.open ? $('dialog .error') : (state || hosted) ? $('#warning') : $('#auth .error');
  text(error, '');
  try { await fn(); }
  catch (e) {
    if (e.message) text(modal.open ? $('dialog .error') : (state || hosted) ? $('#warning') : $('#auth .error'), e.message);
  } finally { button.disabled = false; }
}

function badge(el, label, variant='') {
  el.textContent = label;
  el.className = 'badge ' + variant;
}

function size(bytes) {
  const n = Math.min(4, Math.floor(Math.log10(Math.max(1, bytes)) / 3));
  return Number((bytes / 1000 ** n).toFixed(2)) + ' ' + ['B','KB','MB','GB','TB'][n];
}

async function storage() {
  const request = ++diskRequest;
  text($('#missingDirs'),'');
  $('.storageInfo').hidden = true;
  badge($('#diskStatus'), '检查中', 'neutral');
  text($('#diskHint'), '正在检查媒体目录…');
  try {
    const disk = await api('storage');
    if (!state || request !== diskRequest) return;
    if (!disk.available) {
      badge($('#diskStatus'), '离线', 'caution');
      text($('#diskHint'), '无法访问媒体目录。请检查硬盘连接、挂载位置和卷标识，然后刷新。');
      return;
    }
    if (disk.missing?.length) text($('#missingDirs'),'当前不可用的目录　'+disk.missing.join('、'));
    if (!disk.shared) {
      badge($('#diskStatus'), '共享目录不可用', 'caution');
      text($('#diskHint'), '媒体盘在线，请在媒体库中重新选择共享目录。');
      return;
    }
    badge($('#diskStatus'), '在线');
    const {total,free} = disk;
    if (!total || free > total) {
      text($('#diskHint'), '媒体目录可用，当前系统未提供磁盘容量。');
      return;
    }
    const used = total - free;
    const percent = 100 * used / total;
    $('#total').textContent = size(total);
    $('#used').textContent = size(used);
    $('#free').textContent = size(free);
    $('#arc').setAttribute('stroke-dasharray', percent + ' 100');
    $('#percent').textContent = Math.round(percent) + '%';
    $('#diskHint').hidden = true;
    $('.storageInfo').hidden = false;
  } catch (e) {
    if (!state || request !== diskRequest) return;
    badge($('#diskStatus'), '未知', 'neutral');
    text($('#diskHint'), e.message);
  }
}

const pad = n => String(n).padStart(2, '0');
function date(ms) {
  const d = new Date(ms);
  return d.getFullYear() + '-' + pad(d.getMonth()+1) + '-' + pad(d.getDate()) + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
}

function elapsed() {
  if (!state) return;
  const minutes = Math.floor((state.uptime + (performance.now()-loadedAt)/1000)/60);
  const days = Math.floor(minutes/1440), hours = Math.floor(minutes/60)%24;
  $('#uptime').textContent = (days ? days+' 天 ' : '') + (hours || days ? hours+' 小时 ' : '') + (minutes ? minutes%60+' 分' : '不足 1 分钟');
}
setInterval(elapsed, 15000);

function renderDevices() {
  const query = $('#query').value.toLowerCase().trim();
  const devices = state.devices.filter(d => (d.name+' #'+d.id).toLowerCase().includes(query));
  $('#count').textContent = state.devices.length;
  const rows = $('#rows');
  rows.replaceChildren();
  $('#empty').hidden = devices.length > 0;
  if (!devices.length) {
    $('#empty h3').textContent = query ? '没有匹配的设备' : '暂未配对设备';
    $('#empty p').textContent = query ? '试试其他名称或设备编号。' : state.lan ? '点击「添加设备」，让手机或电视连接媒体库。' : '启用局域网访问后，可添加手机或电视。';
  }
  for (const d of devices.reverse()) {
    const row = $('#deviceRow').content.firstElementChild.cloneNode(true);
    const type = /电视|TV/i.test(d.name) ? 'tv' : /pad|平板/i.test(d.name) ? 'tablet' :
      /手机|iphone|安卓|android|phone|小米|华为|vivo|oppo/i.test(d.name) ? 'phone' : 'screen';
    row.querySelector('.tile').classList.add(type);
    row.querySelector('use').setAttribute('href','#i-'+type);
    row.querySelector('strong').textContent = d.name;
    row.querySelector('.number').textContent = '#' + d.id;
    row.querySelector('time').textContent = date(d.created_at);
    const seen = row.querySelector('.seen');
    seen.textContent = d.last_seen ? date(d.last_seen) : '本次启动后未访问';
    if (d.last_seen) seen.classList.add('recent');
    for (const op of ['rename','revoke']) {
      row.querySelector('.'+op).onclick = () => editDevice(d,op);
    }
    rows.append(row);
  }
}

async function load(checkStorage=true) {
  const epoch = generation;
  const prev = state;
  let data;
  try { data = await api('overview'); }
  catch(e) {
    if (state) badge($('#running'),'连接中断','caution');
    else if (e.message) reset(e.message);
    throw e;
  }
  if (state !== prev || epoch !== generation) return;
  state = data;
  loadedAt = performance.now();
  if (!hosted) {
    $('#loading').hidden = $('#login').hidden = true;
    $('#logout').hidden = false;
  }
  $('#dashboard').hidden = false;
  badge($('#running'),'运行中');
  $('#addressLabel').textContent = data.lan ? '局域网 IP 地址' : '本机地址';
  $('#address').textContent = data.lan ? data.lan.split(':')[0] : location.hostname;
  $('#copy').hidden = !data.lan;
  $('#platform').textContent = (platform[data.platform] || data.platform) + ' · ' + (arch[data.arch] || data.arch);
  $('#updated').textContent = '概览更新于 ' + new Date().toTimeString().slice(0,8);
  elapsed();
  renderDevices();
  document.dispatchEvent(new Event('admin-ready'));
  if (checkStorage) await storage();
}

if (!hosted) {
  $('#auth').onsubmit = e => {
    e.preventDefault();
    action($('#auth button'), async () => {
      await api('login', {code:$('#pin').value.trim()});
      $('#pin').value = '';
      await load();
    });
  };
  $('#logout').onclick = () => action($('#logout'), async () => {
    await api('logout',{});
    reset('');
  });
  $('#refresh').onclick = () => action($('#refresh'), async () => {
    await load();
    if (state) toast('状态已刷新');
  });
  action($('#refresh'),load);
  window.addEventListener('pageshow',e => {
    if (e.persisted) {reset(''); action($('#refresh'),load);}
  });
} else {
  window.mediaConsole = {load, reset, probe:()=>api('relay-test',{})};
}
$('#query').oninput = renderDevices;
$('#copy').onclick = async () => {
  const addr = $('#address');
  try {
    await navigator.clipboard.writeText(addr.textContent);
    toast('服务地址已复制');
  } catch {
    const selection = window.getSelection();
    selection.selectAllChildren(addr);
    let copied = false;
    try { copied = document.execCommand('copy'); } catch {}
    if (copied) selection.removeAllRanges();
    toast(copied ? '服务地址已复制' : '地址已选中，请手动复制');
  }
};

function show(panel,title) {
  for (const el of modal.querySelectorAll('section, form')) el.hidden = el.id !== panel;
  $('#modalTitle').textContent = title;
  text($('dialog .error'),'');
  modal.showModal();
}
function stopPairing() {
  clearInterval(timer);
  pairing = null;
  $('#pairCode').textContent = '';
  $('#cancel').hidden = true;
}
modal.onclose = stopPairing;
$('#back').onclick = $('#close').onclick = () => modal.close();
$('#more').onclick = () => {
  const details = $('#details dl');
  details.replaceChildren();
  for (const [key,value] of [
    ['服务地址',state.lan || location.host],['访问范围',state.lan?'家庭局域网':'仅本机'],
    ['系统架构',$('#platform').textContent],['媒体目录','只读'],
    ['磁盘 UUID 校验',state.volume_check?'已启用':'未启用'],
    ['FFmpeg',state.ffmpeg?'已找到':'未找到'],['ffprobe',state.ffprobe?'已找到':'未找到'],
  ]) {
    const line = document.createElement('div');
    const k = document.createElement('dt'), v = document.createElement('dd');
    k.textContent=key; v.textContent=value;
    line.append(k,v); details.append(line);
  }
  show('details','服务详情');
};

function editDevice(d,op) {
  const rename = op === 'rename';
  const name = $('#newName'), confirm = $('#confirm');
  name.hidden = name.disabled = !rename;
  name.value = d.name;
  $('#prompt').textContent = rename ? '输入新名称，最多 32 个字符。' : '确定撤销「'+d.name+'」的访问权限？设备需要重新配对才能继续访问。';
  confirm.classList.toggle('danger',!rename);
  confirm.textContent = rename ? '保存' : '确认撤销';
  $('#modify').onsubmit = e => {
    e.preventDefault();
    action(confirm, async () => {
      const payload = { id:d.id };
      if (rename) {
        payload.name = name.value.trim();
        if (!payload.name || [...payload.name].length>32) throw new Error('请输入 1 至 32 个字符。');
      }
      await api(op,payload);
      modal.close();
      $('#query').value = '';
      await load(false);
      toast(rename?'设备名称已更新':'已撤销设备授权');
    });
  };
  show('modify',rename?'重命名设备':'撤销设备');
  if (rename) name.select();
  else $('#back').focus();
}

async function issue() {
  const result = await api('pair',{});
  stopPairing();
  if (!modal.open) show('pair','添加设备');
  const current = pairing = result;
  $('#target').textContent = $('#address').textContent;
  $('#pairCode').textContent = result.code;
  $('#cancel').hidden = false;
  const end = performance.now() + result.ttl * 1000;
  let checking = false;
  function tick() {
    const seconds = Math.ceil((end-performance.now()) / 1000);
    if (seconds <= 0) {
      stopPairing();
      $('#countdown').textContent = '配对码已过期，请重新生成。';
      return;
    }
    $('#countdown').textContent = '一次有效 · 剩余 ' + pad(Math.floor(seconds/60)) + ':' + pad(seconds%60);
    if (seconds%2 || checking || document.hidden) return;
    checking = true;
    api('pair').then(async status => {
      if (pairing !== current) return;
      text($('dialog .error'),'');
      if (status.generation !== current.generation || !status.active) {
        stopPairing();
        if (status.generation === current.generation && status.paired) {
          modal.close();
          $('#query').value = '';
          await load(false);
          toast('新设备已配对');
        } else $('#countdown').textContent = '配对码已失效，请重新生成。';
      }
    }).catch(e => {
      if (modal.open && pairing === current) text($('dialog .error'),e.message);
      else if (state && e.message) text($('#warning'),e.message);
    }).finally(() => { checking=false; });
  }
  timer = setInterval(tick,1000);
  tick();
}

$('#add').onclick = () => {
  if (!state.lan) show('local','开启局域网访问');
  else action($('#add'),issue);
};
$('#renew').onclick = () => action($('#renew'),issue);
$('#cancel').onclick = () => action($('#cancel'),async () => {
  await api('cancel',{generation:pairing.generation});
  stopPairing();
  $('#countdown').textContent = '已作废，可重新生成配对码。';
});

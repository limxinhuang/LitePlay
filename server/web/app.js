'use strict';
const $ = (id) => document.getElementById(id);
const video = document.querySelector('video');
const local = ['127.0.0.1', 'localhost'].includes(location.hostname);
let path = [{ name: '媒体库', id: '', scroll: 0 }];
let episodes = [],
  session = null,
  generation = 0;

function show(id) {
  for (const view of ['pair', 'prefs', 'library', 'watch']) $(view).hidden = view !== id;
  $('settings').hidden = id !== 'library';
  notice('');
}
function notice(message) {
  $('notice').textContent = message;
  $('notice').hidden = !message;
}
function element(tag, text, cls) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (cls) node.className = cls;
  return node;
}
function icon(kind) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const shape = document.createElementNS(svg.namespaceURI, 'path');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  shape.setAttribute('fill', 'currentColor');
  shape.setAttribute('fill-rule', 'evenodd');
  shape.setAttribute(
    'd',
    {
      folder: 'M2 6q0-2 2-2h6l2 2h8q2 0 2 2v10q0 2-2 2H4q-2 0-2-2Z',
      video: 'M2 6q0-2 2-2h16q2 0 2 2v12q0 2-2 2H4q-2 0-2-2Zm8 2v8l6-4Z',
      play: 'M12 1a11 11 0 1 0 .01 0M10 7v10l7-5Z',
    }[kind],
  );
  svg.append(shape);
  return svg;
}
function time(ms) {
  const s = Math.floor(ms / 1000);
  return (
    (s >= 3600 ? Math.floor(s / 3600) + ':' : '') +
    [Math.floor(s / 60) % 60, s % 60].map((v) => String(v).padStart(2, '0')).join(':')
  );
}
function size(bytes) {
  return bytes >= 1073741824
    ? (bytes / 1073741824).toFixed(1) + ' GB'
    : Math.ceil(bytes / 1048576) + ' MB';
}
async function api(url, method = 'GET', body, keepalive = false) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 30000);
  try {
    const res = await fetch(url, {
      method,
      redirect: 'error',
      credentials: 'same-origin',
      headers: { 'X-LitePlay': '1', 'Content-Type': 'application/json' },
      keepalive,
      body: body ? JSON.stringify(body) : undefined,
      signal: controller.signal,
    });
    if (!res.ok) {
      const errors = {
        400: '请核对设备名称和六位配对码。',
        401: '设备未配对或授权已撤销。',
        403: '无权访问，请从服务地址重新打开。',
        404: '文件已变更或不存在，请返回并刷新目录。',
        409: '其他设备已更新进度，本次停止保存。返回后重新打开即可接续。',
        429: '尝试次数过多，请在服务端重新生成配对码。',
        503: '媒体盘未挂载，请检查连接。',
      };
      const msg =
        url === '/web/pair' && res.status === 401
          ? '配对码错误或已过期，请重新输入。'
          : errors[res.status];
      throw Object.assign(new Error(msg || '服务暂时不可用，请稍后重试。'), { status: res.status });
    }
    return res.status === 204 ? null : await res.json();
  } catch (error) {
    if (error.status) throw error;
    throw new Error('连接中断或超时，请检查 Wi-Fi 和服务端。');
  } finally {
    clearTimeout(timeout);
  }
}
function problem(error) {
  if (error.status === 401) {
    discard();
    $('title').textContent = '';
    $('crumbs').replaceChildren();
    episodes = [];
    $('cards').replaceChildren();
    $('rows').replaceChildren();
    path = path.slice(0, 1);
    show('pair');
  }
  notice(error.message);
}

$('pair').onsubmit = async (event) => {
  event.preventDefault();
  const button = $('pair').querySelector('button');
  button.disabled = true;
  try {
    await api('/web/pair', 'POST', { name: $('name').value.trim(), code: $('code').value });
    await library();
  } catch (e) {
    problem(e);
  } finally {
    $('code').value = '';
    button.disabled = false;
  }
};
$('forget').hidden = local;
$('forget').onclick = async () => {
  if (!confirm('清除此浏览器的配对凭据？如需撤销授权，请在服务端执行 revoke。')) return;
  try {
    await api('/web/forget', 'POST');
    location.reload();
  } catch (e) {
    problem(e);
  }
};
for (const key of ['rewind', 'autoNext']) {
  try {
    const value = localStorage.getItem(key);
    if (value !== null) $(key).checked = value === 'true';
  } catch {}
  $(key).onchange = () => {
    try {
      localStorage.setItem(key, String($(key).checked));
    } catch {
      notice('浏览器未允许保存设置，仅本次生效。');
    }
  };
}
const here = () => path[path.length - 1];
$('settings').onclick = () => {
  here().scroll = scrollY;
  show('prefs');
};
$('done').onclick = () => {
  show('library');
  scrollTo(0, here().scroll);
};
$('refresh').onclick = () => {
  here().scroll = scrollY;
  library();
};

function card(item) {
  const button = element('button', null, 'card');
  const bar = element('progress');
  bar.max = item.duration_ms;
  bar.value = item.position_ms;
  const label =
    time(bar.value) + ' / ' + time(bar.max) + ' · ' + Math.floor((bar.value * 100) / bar.max) + '%';
  button.append(element('strong', item.name), element('small', label), icon('play'), bar);
  button.onclick = () => openVideo(item);
  return button;
}
function row(item) {
  const button = element('button', null, 'row ' + item.kind);
  const folder = item.kind === 'folder';
  button.append(
    icon(item.kind),
    element('span', item.name),
    element('small', folder ? '›' : size(item.size_bytes)),
  );
  button.onclick = () => {
    if (!folder) return openVideo(item);
    here().scroll = scrollY;
    path.push({ ...item, scroll: 0 });
    library();
  };
  return button;
}
async function library() {
  const load = ++generation;
  show('library');
  $('recent').hidden = true;
  $('crumbs').replaceChildren();
  path.forEach((dir, i) => {
    const button = element('button', dir.name);
    button.onclick = () => {
      path.length = i + 1;
      library();
    };
    if (i) $('crumbs').append(element('span', '/'));
    $('crumbs').append(button);
  });
  $('crumbs').scrollLeft = $('crumbs').scrollWidth;
  $('rows').replaceChildren(element('p', '正在读取目录…'));
  try {
    const [folder, recent] = await Promise.all([
      api('/folders' + (here().id ? '?id=' + here().id : '')),
      here().id ? null : api('/continue'),
    ]);
    if (generation !== load) return;
    episodes = folder.items.filter((v) => v.kind === 'video');
    $('rows').replaceChildren(...folder.items.map(row));
    if (!folder.items.length) $('rows').append(element('p', '此目录没有可播放的视频。'));
    if (recent && recent.items.length) {
      $('cards').replaceChildren(...recent.items.map(card));
      $('recent').hidden = false;
    }
    scrollTo(0, here().scroll);
  } catch (e) {
    if (generation === load) {
      $('rows').replaceChildren();
      if (e.status === 401) show('pair');
      else problem(e);
    }
  }
}

// 每个播放器实例只允许一个在途写入。冲突后不采用对方的版本重试。
function save(s, ended = false) {
  if (!s || !s.started || s.blocked || !s.ready || video.seeking || video.error) return s?.saving;
  const duration = s.plan.duration_ms || Math.round(video.duration * 1000);
  if (!Number.isFinite(duration) || duration <= 0) return;
  const pos = ended ? duration : Math.min(duration, Math.max(0, Math.round(video.currentTime * 1000)));
  if (pos === s.last && !s.saving) return;
  s.pending = { position_ms: pos, duration_ms: duration };
  if (!s.saving) s.saving = flush(s);
  return s.saving;
}
async function flush(s) {
  try {
    while (s.pending && !s.blocked) {
      const data = s.pending;
      s.pending = null;
      if (data.position_ms === s.last) continue;
      const updated = await api(
        '/progress/' + s.item.id,
        'PUT',
        { ...data, expected_revision: s.revision },
        true,
      );
      s.revision = updated.revision;
      s.last = updated.position_ms;
      if (session === s) $('info').textContent = s.label + ' · 已保存 ' + time(s.last);
    }
  } catch (e) {
    s.blocked = [401, 403, 404, 409].includes(e.status);
    s.pending = null;
    if (session === s) problem(e);
  } finally {
    s.saving = null;
  }
}
function discard() {
  session?.loading?.abort();
  generation++;
  session = null;
  video.onpause =
    video.onplaying =
    video.onended =
    video.onerror =
    video.onloadedmetadata =
    video.onseeked =
      null;
  video.pause();
  video.removeAttribute('src');
  video.replaceChildren();
  video.load();
}
async function leave() {
  const s = session;
  video.pause();
  await save(s);
  if (session !== s) return false;
  discard();
  return true;
}
$('back').onclick = async () => {
  if (await leave()) library();
};
async function change(step) {
  const item = session?.siblings[session.index + step];
  if (item && (await leave())) openVideo(item);
}
$('next').onclick = () => change(1);
$('prev').onclick = () => change(-1);
$('rate').onchange = () => {
  video.playbackRate = Number($('rate').value);
};
setInterval(() => {
  if (!video.paused) save(session);
}, 5000);
document.addEventListener('visibilitychange', () => {
  if (document.hidden) save(session);
});
window.addEventListener('pagehide', () => save(session));

async function openVideo(item) {
  if (!$('library').hidden) here().scroll = scrollY;
  const load = ++generation;
  const s = (session = { item, siblings: episodes, index: episodes.findIndex((v) => v.id === item.id) });
  $('audio').disabled = false;
  show('watch');
  scrollTo(0, 0);
  $('title').textContent = item.name;
  $('info').textContent = '正在检查视频格式…';
  $('hint').textContent = '';
  $('audioBox').hidden = $('subBox').hidden = true;
  $('prev').disabled = s.index <= 0;
  $('next').disabled = s.index < 0 || s.index >= episodes.length - 1;
  try {
    const [p, plan] = await Promise.all([api('/progress/' + item.id), api('/play/' + item.id)]);
    if (generation !== load) return;
    s.plan = plan;
    s.revision = p.revision;
    const start = p.completed ? 0 : Math.max(0, p.position_ms - ($('rewind').checked ? 3000 : 0));
    s.start = start;
    $('hint').textContent = plan.message || '';
    if (plan.mode === 'unsupported') {
      $('info').textContent = '此视频无法在浏览器播放';
      return;
    }
    if (s.index < 0 && plan.folder_id) {
      const dir = await api('/folders?id=' + plan.folder_id);
      if (generation !== load) return;
      s.siblings = dir.items.filter((v) => v.kind === 'video');
      s.index = s.siblings.findIndex((v) => v.id === item.id);
      $('prev').disabled = s.index <= 0;
      $('next').disabled = s.index < 0 || s.index >= s.siblings.length - 1;
    }
    tracks(s);
    await selectAudio(s, start);
  } catch (e) {
    if (generation === load) {
      $('info').textContent = '';
      problem(e);
    }
  }
}

function hlsAvailable() {
  return !!(
    video.canPlayType('application/vnd.apple.mpegurl') || video.canPlayType('application/x-mpegURL')
  );
}
function tracks(s) {
  const { audio, subtitles, mode } = s.plan;
  const name = (t, i) =>
    [i + 1, t.tags.title || t.tags.language, t.codec_name.toUpperCase()].filter(Boolean).join(' · ');
  $('audio').replaceChildren();
  audio.forEach((t, i) => {
    const option = new Option(name(t, i), String(i));
    option.disabled = i > 0 && !hlsAvailable();
    $('audio').add(option);
  });
  if (audio.length && hlsAvailable()) $('audio').add(new Option('静音视频轨', '-1'));
  $('audioBox').hidden = !audio.length || (mode === 'direct' && audio.length === 1);
  $('sub').replaceChildren(new Option('关闭', '-1'));
  subtitles.forEach((t, i) => {
    const text = ['subrip', 'ass', 'ssa', 'webvtt', 'mov_text', 'text'].includes(t.codec_name);
    const option = new Option(name(t, i) + (text ? '' : ' · 不支持'), String(i));
    option.disabled = !text;
    $('sub').add(option);
    if (!text)
      $('hint').textContent +=
        ' ' +
        (t.codec_name === 'hdmv_pgs_subtitle' ? 'PGS 图形字幕' : t.codec_name) +
        ' 无法转换为文本，请使用原生客户端。';
  });
  $('subBox').hidden = subtitles.length === 0;
}
function subtitle(s) {
  video.replaceChildren();
  const index = Number($('sub').value);
  if (index < 0) return;
  const track = element('track');
  track.kind = 'subtitles';
  track.label = $('sub').selectedOptions[0].text;
  track.src = '/sub/' + s.item.id + '/' + index + '.vtt';
  track.default = true;
  track.onerror = () => {
    if (session === s && track.isConnected)
      notice('字幕转换失败或超时，请检查服务端 FFmpeg 或选择其他字幕。');
  };
  video.append(track);
  track.track.mode = 'showing';
}
$('sub').onchange = () => {
  if (session) subtitle(session);
};
$('audio').onchange = async () => {
  const s = session;
  if (!s?.plan) return;
  const at = s.ready ? Math.round(video.currentTime * 1000) : s.start;
  video.pause();
  await save(s);
  if (session === s) await selectAudio(s, at);
};
async function selectAudio(s, start) {
  s.start = start;
  const index = s.plan.audio.length ? Number($('audio').value) : -1;
  const direct = s.plan.mode === 'direct' && (index === 0 || !s.plan.audio.length);
  if (direct) {
    playSource(s, '/stream/' + s.item.id, start, '原画直放');
    return;
  }
  if (!hlsAvailable()) {
    $('info').textContent = '浏览器不支持原生 HLS，请在 iPad Safari 或原生客户端打开。';
    return;
  }
  s.ready = s.started = false;
  video.onerror = null;
  video.removeAttribute('src');
  video.load();
  $('info').textContent = '正在读取关键帧…';
  $('audio').disabled = true;
  const url = '/hls/' + s.item.id + '/' + index + '/index.m3u8';
  try {
    s.loading = new AbortController();
    const response = await fetch(url, {
      credentials: 'same-origin',
      redirect: 'error',
      signal: s.loading.signal,
    });
    if (session !== s) return;
    if (!response.ok) {
      if (response.status === 401) problem({ status: 401, message: '授权已撤销，请重新配对。' });
      else notice('无法建立分片索引，请检查媒体盘、关键帧间隔或 FFmpeg 版本。');
      $('info').textContent = '兼容播放不可用';
      return;
    }
    const codec = s.plan.audio[index]?.codec_name;
    const label =
      'HLS · 原画封装' + (codec && codec !== 'aac' ? ' · ' + codec.toUpperCase() + ' 转 AAC' : '');
    playSource(s, url, start, label);
  } catch {
    if (session === s) notice('网络中断，无法加载分片列表。');
  } finally {
    if (session === s) $('audio').disabled = false;
  }
}

function playSource(s, url, start, label) {
  s.ready = s.started = false;
  s.label = label;
  $('info').textContent = label + (start ? ' · 从 ' + time(start) + ' 继续' : '');
  video.onloadedmetadata = () => {
    if (session !== s) return;
    if (start && (!Number.isFinite(video.duration) || start < video.duration * 1000))
      video.currentTime = start / 1000;
    video.playbackRate = Number($('rate').value);
    s.ready = true;
  };
  video.onplaying = () => {
    if (s.ready) s.started = true;
  };
  video.onpause = () => save(s, video.ended);
  video.onseeked = () => {
    if (video.paused) save(s);
  };
  video.onended = async () => {
    await save(s, true);
    if (session === s && !s.blocked && $('autoNext').checked && !$('next').disabled) change(1);
  };
  video.onerror = async () => {
    if (session !== s) return;
    try {
      const health = await api('/health');
      if (session === s)
        notice(
          health.media_available
            ? '浏览器无法解码此视频，请检查编码或使用原生客户端。'
            : '媒体盘未挂载，请检查连接。',
        );
    } catch (e) {
      if (session === s) problem(e);
    }
  };
  video.src = url;
  subtitle(s);
  video.play().catch(() => {
    if (session === s && video.paused && !video.error) $('info').textContent += ' · 请轻触播放';
  });
}
library();

'use strict';

// 只在管理员正在查看页面时刷新主机和取流数据。容量、SMART、目录遍历单独触发。
(() => {
  let polling, scanning, busy = false, catalog, candidate, browseID = 0, epoch = 0;

  function power(flags) {
    if (flags == null) return '未读到供电数据，需树莓派 vcgencmd 支持。';
    const labels = ['欠压','频率受限','降频','达到软温限'];
    const current = labels.filter((_,i) => flags & (1 << i));
    const past = labels.filter((_,i) => flags & (1 << (16+i)));
    return [current.length ? '当前：'+current.join('、') : '当前无欠压或降频标记',
      past.length ? '本次启动曾出现'+past.join('、') : ''].filter(Boolean).join(' · ');
  }

  function hardware(s) {
    $('#cpu').textContent = s.cpu == null ? '—' : s.cpu.toFixed(1)+'%';
    $('#cpuBar').value = s.cpu || 0;
    const valid = s.memory>0 && s.available<=s.memory;
    const used = s.memory - s.available;
    $('#memory').textContent = valid ? size(used)+' / '+size(s.memory) : '—';
    $('#memoryBar').value = valid ? 100*used/s.memory : 0;
    $('#temperature').textContent = s.temperature == null ? '—' : s.temperature.toFixed(1)+' °C';
    $('#load').textContent = s.load == null ? '—' : s.load.toFixed(2);
    const note = state.platform === 'linux' ? power(s.throttled) : '树莓派传感器数据在 Linux 上提供。';
    $('#power').textContent = note;
    $('#power').className = s.throttled == null ? '' : (s.throttled & 15) ? 'urgent' : s.throttled ? 'past' : 'fine';
  }

  function streams(play) {
    $('#active').textContent = play.active.length+' 台活跃';
    $('#speed').textContent = (play.bytes_per_second*8/1e6).toFixed(2);
    $('#bytes').textContent = size(play.bytes_per_second)+'/s';
    const max = Math.max(1,...play.history);
    const points = play.history.map((v,i) => (i*12)+','+(45-42*v/max).toFixed(2)).join(' L');
    $('#curve').setAttribute('d','M'+points);
    $('#area').setAttribute('d','M'+points+' V48 H0 Z');
    const names = play.active.map(id => id===0 ? '本机' : state.devices.find(d => d.id===id)?.name || '设备 #'+id);
    $('#viewers').textContent = names.length ? names.join('、') : '目前没有活跃的播放设备';
  }

  async function updateLive() {
    if (!state || document.hidden || busy) return;
    busy = true;
    const ticket = epoch;
    try {
      const data = await api('live');
      if (!state || ticket !== epoch) return;
      hardware(data.system);
      streams(data.playback);
      if (hosted) {
        const remote=data.remote;
        $('#remoteLive').hidden=!remote;
        if(remote) $('#remoteNumbers').textContent=(remote.active?'传输中':'空闲')+
          ' · 近 5 秒平均 '+remote.mbps.toFixed(2)+' Mbps · 近 30 秒 '+remote.requests+' 次请求，替换 '+remote.replaced+' 次';
      }
      $('#sampleTime').textContent = new Date().toTimeString().slice(0,8)+' 采样';
      badge($('#running'),'运行中');
      $('.monitor').classList.remove('stale');
    } catch {
      if (!state || ticket !== epoch) return;
      $('#sampleTime').textContent = '采样中断';
      if (hosted) $('#remoteLive').hidden=true;
      badge($('#running'),'连接中断','caution');
      $('.monitor').classList.add('stale');
    } finally { busy = false; }
  }

  $('#explain').onclick = () => show('aboutLive','播放统计说明');
  const smartMessages = {
    passed:'SMART 整体健康检查通过，仍请定期备份重要文件。',
    warning:'检测到异常属性或历史错误，请备份数据并复核硬盘状态。',
    failed:'硬盘报告健康异常，请优先备份重要数据。',
    sleep:'硬盘处于休眠状态。使用硬盘后可重试。',
    unknown:'获得了部分读数，无法确认整体健康状态。',
    offline:'媒体卷未连接或检查时已更换。',
    missing:'未找到 smartctl。请在树莓派上安装 smartmontools。',
    uuid:'请先用 -volume-uuid 指定媒体分区，避免检查到系统盘。',
    permission:'服务账户无权读取 SMART。可按部署指南用独立命令生成只读快照。',
    unavailable:'无法读取 SMART，请检查权限和 USB 硬盘盒兼容性。',
    unsupported:'无法获取 SMART，请检查磁盘类型和 USB 转接芯片支持情况。',
    timeout:'设备响应超时，请稍后重试。',
  };
  $('#health').onclick = () => {
    show('smart','硬盘健康');
    const linux = state.platform==='linux';
    $('#smartHint').textContent = linux ? '只读检查媒体盘的 SMART 状态。部分 USB 硬盘可能被唤醒，检查只在点击时运行。' : '硬盘 SMART 检查在树莓派等 Linux 服务器上提供。';
    $('#smartValues').replaceChildren();
    $('#checkSmart').hidden = !linux;
  };
  $('#checkSmart').onclick = () => action($('#checkSmart'), async () => {
    $('#smartValues').replaceChildren();
    $('#smartHint').textContent = '正在读取 SMART…';
    let data;
    try { data = await api('smart',{}); }
    catch (e) {
      $('#smartHint').textContent = '未能完成检查。';
      throw e;
    }
    if (!state) return;
    $('#smartHint').textContent = smartMessages[data.status] || smartMessages.unavailable;
    for (const [label,value] of [
      ['数据来源', data.snapshot ? '本机快照 · '+date(data.snapshot) : null],
      ['硬盘温度',data.temperature==null?null:data.temperature+' °C'],
      ['通电时间',data.hours==null?null:data.hours+' 小时'],
      ['重映射扇区原始值',data.reallocated],
      ['待处理扇区原始值',data.pending],
    ]) {
      if (value==null) continue;
      const line = document.createElement('div');
      const title = document.createElement('dt'), detail = document.createElement('dd');
      title.textContent=label; detail.textContent=value;
      line.append(title,detail); $('#smartValues').append(line);
    }
  });

  const label = dir => dir==='.' ? '整个媒体根目录' : dir;
  function icon(id) {
    const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
    const use=document.createElementNS(svg.namespaceURI,'use');
    use.setAttribute('href','#i-'+id);
    svg.setAttribute('aria-hidden','true');
    svg.append(use);
    return svg;
  }
  function chips(host, paths, remove) {
    host.replaceChildren();
    for (const path of paths) {
      const chip=document.createElement(remove?'button':'span');
      chip.append(icon('folder'),document.createTextNode(label(path)));
      if (remove) {
        chip.setAttribute('aria-label','移除 '+label(path));
        chip.append(icon('x'));
        chip.onclick=()=>remove(path);
      }
      host.append(chip);
    }
  }
  function bars(element, groups, count) {
    element.replaceChildren();
    for (const group of groups || []) {
      const line = document.createElement('div');
      const name = document.createElement('span'), n = document.createElement('strong');
      name.textContent = group.name || '当前目录';
      n.textContent = group.count;
      const bar = document.createElement('progress');
      bar.max = count || 1;
      bar.value = group.count;
      line.append(name,bar,n);
      element.append(line);
    }
  }

  function renderLibrary(data) {
    clearTimeout(scanning);
    catalog=data;
    const empty=!data.directories.length;
    $('#currentDir').textContent=data.whole_volume?'整盘模式 · 启动时自动扫描':empty?'暂无共享目录':data.directory?'单目录模式':data.directories.length+' 个共享目录';
    chips($('#sources'),data.whole_volume?[]:data.directories);
    $('#choose').hidden=!!data.whole_volume;
    $('#groupTitle').textContent=data.directory?'按一级目录':'按共享目录';
    const scan = data.scan;
    const running = scan.status==='running';
    if (hosted) $('#librarySummary').textContent=running?'扫描中':scan.status==='done'?scan.count+' 部':'查看';
    $('#choose').disabled=running;
    $('#scan').disabled=empty;
    $('#scan').textContent=running ? '停止扫描' : scan.status==='done' ? '重新扫描' : '扫描影片';
    $('#breakdown').hidden = scan.status!=='done' || !scan.count;
    const notes = {
      running:'正在扫描，已找到 '+scan.count+' 个视频文件…',
      done:scan.count+' 个视频文件 · '+size(scan.bytes)+' · '+date(scan.finished)+' 扫描'+(scan.skipped ? ' · 跳过 '+scan.skipped+' 项' : ''),
      stopped:'扫描已停止，未修改影片或进度。',
      offline:'未能完成扫描，请检查媒体盘和目录权限。'
    };
    $('#scanInfo').textContent = empty ? '点击「管理目录」添加要共享的文件夹。' : notes[scan.status] || '扫描共享目录及其子目录，统计影片数量、大小和分类。';
    if (scan.status==='done') {
      bars($('#folderStats'),scan.folders,scan.count);
      bars($('#formatStats'),scan.formats,scan.count);
    }
    if (running && !document.hidden) scanning=setTimeout(refreshLibrary,1200);
  }
  let libraryRequest=0;
  async function refreshLibrary(op='library') {
    const ticket=++libraryRequest;
    try {
      const data=await api(op, op==='library'?undefined:{});
      if (state && ticket===libraryRequest) renderLibrary(data);
    } catch (e) {
      if (state && ticket===libraryRequest) text($('#warning'),e.message);
    }
  }
  $('#scan').onclick = () => action($('#scan'),() => {
    if (catalog?.scan.status==='running') return refreshLibrary('stop-scan');
    storage();
    return refreshLibrary('scan');
  });

  let draft, saving=false;
  function selection() {
    for (const box of $('#directories').querySelectorAll('input')) box.checked=draft.has(box.value);
    chips($('#chosen'),draft,path=>{draft.delete(path);selection();});
    $('#selectedCount').textContent='已选 '+draft.size+' 个目录';
    $('#clearDirs').hidden=!draft.size;
    const changed=draft.size!==catalog.directories.length || catalog.directories.some(d=>!draft.has(d));
    $('#selectDir').disabled=!changed || saving;
    $('#selectDir').textContent=draft.size?'保存并扫描':'停止共享';
    $('#scopeNote').textContent=!draft.size ? '保存后所有播放器将看到空库，影片和进度会保留。' :
      draft.has('.') ? '当前选择会共享根目录下的所有内容。勾选子目录即可改为只共享所选目录。' :
      '仅共享上方所选目录。父子目录重叠时保留最后勾选的一项。移除不会删除文件。';
  }
  function row(path,name) {
    const line=document.createElement('div');
    const wrap=document.createElement('label');
    const box=document.createElement('input');
    box.type='checkbox';
    box.value=path;
    box.setAttribute('aria-label','共享 '+label(path));
    box.onchange=()=>{
      if (box.checked) {
        for (const prev of draft) {
          if (prev==='.' || path==='.' || path.startsWith(prev+'/') || prev.startsWith(path+'/')) draft.delete(prev);
        }
        draft.add(path);
      } else draft.delete(path);
      selection();
    };
    wrap.append(box);
    line.append(wrap);
    if (path==='.') {
      wrap.append(document.createTextNode('共享整个媒体根目录'));
    } else {
      const button=document.createElement('button');
      button.append(icon('folder'),document.createTextNode(name));
      button.onclick=()=>browse(path);
      line.append(button);
    }
    $('#directories').append(line);
  }

  async function browse(dir) {
    const ticket=++browseID;
    $('#parent').hidden=dir==='.';
    $('#parent').disabled=true;
    $('#directories').replaceChildren();
    $('#candidate').textContent='正在读取…';
    text($('dialog .error'),'');
    try {
      const data=await api('browse',{directory:dir});
      if (!state || ticket!==browseID || !modal.open || $('#picker').hidden) return;
      candidate=data.directory;
      $('#candidate').textContent=candidate==='.'?'':' / '+candidate.split('/').join(' / ');
      $('#parent').disabled=false;
      if (candidate==='.' && !catalog.shared_only) row('.','');
      for (const name of data.folders) row(candidate==='.'?name:candidate+'/'+name,name);
      if (!data.folders.length) $('#directories').append('没有子目录');
      selection();
    } catch (e) {
      if (state && ticket===browseID && modal.open && !$('#picker').hidden) {
        $('#candidate').textContent='无法打开目录';
        text($('dialog .error'),e.message);
      }
    }
  }
  $('#choose').onclick=()=>{
    if (!catalog || saving) return;
    draft=new Set(catalog.directories);
    show('picker','管理共享目录');
    selection();
    browse('.');
  };
  $('#clearDirs').onclick=()=>{draft.clear();selection();};
  $('#parent').onclick=()=>browse(candidate.split('/').slice(0,-1).join('/') || '.');
  $('#rootDir').onclick=()=>browse('.');
  $('#cancelDirs').onclick=()=>modal.close();
  $('#selectDir').onclick=()=>action($('#selectDir'),async ()=>{
    const directories=[...draft];
    saving=true;
    $('#picker').inert=true;
    try {
      if (draft.has('.')) await api('select',{directory:'.'});
      else await api('sources',{directories});
      if (!state) return;
      if (!$('#picker').hidden) modal.close();
      storage();
      await refreshLibrary();
      if (directories.length) await refreshLibrary('scan');
      toast('共享目录已更新，请刷新播放器');
    } finally {
      saving=false;
      $('#picker').inert=false;
    }
  });

  function start() {
    clearInterval(polling);
    clearTimeout(scanning);
    if (!state || document.hidden) return;
    updateLive();
    refreshLibrary();
    polling=setInterval(updateLive,3000);
  }
  document.addEventListener('admin-ready',start);
  document.addEventListener('visibilitychange',start);
  document.addEventListener('admin-reset',()=>{
    if (hosted) $('#remoteLive').hidden=true;
    epoch++; browseID++; libraryRequest++;
    catalog=null;
    draft=null;
    $('#sources').replaceChildren();
    $('#chosen').replaceChildren();
    $('#choose').disabled=true;
    $('#scan').disabled=true;
    $('#directories').replaceChildren();
    $('#breakdown').hidden=true;
    $('#viewers').textContent='';
    start();
  });
  if (state) start();
})();

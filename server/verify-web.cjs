// 在新建的临时目录中验收嵌入网页。使用本机 Chrome 或 Playwright WebKit。
const { chromium, webkit } = require('playwright');
const { execFileSync, spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { once } = require('node:events');
const { setTimeout: wait } = require('node:timers/promises');
const url = 'http://127.0.0.1:8080';
const useWebkit = process.argv.includes('--webkit');

// 独立的 HLS 测试页仅复用服务端分片。正式页面只使用 Safari 原生播放器。
async function verifyHLS(browser, folder, src) {
  const srt = path.join(path.dirname(folder), 'sample.srt');
  fs.writeFileSync(srt, '1\n00:00:12,000 --> 00:00:19,000\n字幕测试\n');
  execFileSync('ffmpeg', [
    '-v',
    'error',
    '-i',
    src,
    '-f',
    'lavfi',
    '-i',
    'anullsrc=r=48000',
    '-i',
    srt,
    '-t',
    '30',
    '-c:v',
    'copy',
    '-c:a',
    'ac3',
    '-c:s',
    'srt',
    path.join(folder, '第 3 集.mkv'),
  ]);
  const dir = (await (await fetch(url + '/folders')).json()).items[0];
  const item = (await (await fetch(url + '/folders?id=' + dir.id)).json()).items[1];
  const page = await browser.newPage();
  await page.route(url + '/hls-test', (route) =>
    route.fulfill({ contentType: 'text/html', body: '<video muted></video>' }),
  );
  await page.goto(url + '/hls-test');
  await page.addScriptTag({ path: require.resolve('hls.js') });
  page.on('console', (m) => console.log(m.text()));
  await page.evaluate((id) => {
    const v = document.querySelector('video');
    const h = new Hls({ enableWorker: false });
    window.failures = [];
    h.on(Hls.Events.ERROR, (_, e) => {
      if (e.fatal || e.details === 'bufferSeekOverHole' || e.details === 'bufferStalledError')
        window.failures.push(e.details);
    });
    h.attachMedia(v);
    h.loadSource('/hls/' + id + '/0/index.m3u8');
    const t = document.createElement('track');
    t.kind = 'subtitles';
    t.src = '/sub/' + id + '/0.vtt';
    t.default = true;
    v.append(t);
    t.track.mode = 'showing';
    v.play();
  }, item.id);
  await page.waitForFunction(() => document.querySelector('video').currentTime > 0.5);
  await page.locator('video').evaluate((v) => {
    v.currentTime = 9.5;
  });
  await page.waitForFunction(() => document.querySelector('video').currentTime > 10.5);
  await page.locator('video').evaluate((v) => {
    v.currentTime = 23;
  });
  await page.waitForFunction(() => document.querySelector('video').currentTime > 23.5);
  await page.locator('video').evaluate((v) => {
    v.currentTime = 14;
  });
  await page.waitForFunction(() => {
    const v = document.querySelector('video');
    return v.currentTime > 14.2 && v.currentTime < 18 && v.textTracks[0].activeCues.length === 1;
  });
  const [w, d] = await page.locator('video').evaluate((v) => [v.videoWidth, v.duration]);
  assert.deepEqual(await page.evaluate(() => window.failures), []);
  assert.equal(w, 640);
  assert(Math.abs(d - 30) < 0.2);
  console.log('HLS · 10 s boundary, seek 23 → 14 s, VTT, duration', d);
  await page.close();
}

async function check() {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'liteplay-web-'));
  let child, browser;
  try {
    const media = path.join(tmp, 'media');
    const folder = path.join(media, '家庭 剧集');
    fs.mkdirSync(folder, { recursive: true });
    const src = path.join(folder, '第 2 集.mp4');
    const hash = () => createHash('sha256').update(fs.readFileSync(src)).digest('hex');
    execFileSync('ffmpeg', [
      '-v',
      'error',
      '-f',
      'lavfi',
      '-i',
      'testsrc2=size=640x360:rate=24',
      '-t',
      '30',
      '-an',
      '-c:v',
      'libx264',
      '-threads',
      '2',
      '-g',
      '48',
      '-pix_fmt',
      'yuv420p',
      '-movflags',
      '+faststart',
      src,
    ]);
    const before = hash();
    const exe = path.join(tmp, 'liteplay.exe');
    execFileSync('go', ['build', '-trimpath', '-o', exe, '.'], { cwd: __dirname });
    child = spawn(exe, ['-media', media, '-data', path.join(tmp, 'data')], {
      windowsHide: true,
      stdio: 'ignore',
    });
    const limit = Date.now() + 10000;
    for (;;) {
      await wait(150);
      assert.equal(child.exitCode, null, '检查 8080 是否空闲');
      const res = await fetch(url + '/folders').catch(() => null);
      if (res?.ok && (await res.json()).items[0]?.name === '家庭 剧集') break;
      assert(Date.now() < limit, '启动失败');
    }
    browser = useWebkit ? await webkit.launch() : await chromium.launch({ channel: 'chrome', args: ['--explicitly-allowed-ports=' + new URL(url).port] });
    const page = await browser.newPage({ viewport: { width: 820, height: 1080 }, hasTouch: true });
    const errors = [];
    page.on('pageerror', (error) => {
      errors.push(error.message);
      console.error(error.message);
    });
    page.setDefaultTimeout(useWebkit ? 60000 : 15000);
    await page.goto(url, { waitUntil: 'domcontentloaded' });
    console.log('page loaded');
    await page.locator('.folder').tap();
    await page.locator('.video').first().tap();
    await page.waitForFunction(() => document.querySelector('video').readyState >= 1);
    const play = () => page.locator('video').evaluate((v) => v.play());
    await play();
    await page.waitForFunction(() => document.querySelector('video').currentTime > 1);
    const frame = await page.locator('video').evaluate((v) => [v.videoWidth, v.videoHeight]);
    console.log('video dimensions', frame);
    const colors = await page.locator('video').evaluate((v) => {
      const c = document.createElement('canvas');
      const ctx = c.getContext('2d');
      ctx.drawImage(v, 0, 0, 100, 56);
      return new Set(new Uint32Array(ctx.getImageData(0, 0, 100, 56).data.buffer)).size;
    });
    console.log('distinct colors', colors);
    assert(colors > 100);
    if (!useWebkit) {
      assert.deepEqual(frame, [640, 360]);
    } else
      console.log(
        'WebKit HLS capability',
        await page.locator('video').evaluate((v) => v.canPlayType('application/vnd.apple.mpegurl')),
      );
    const recents = async () => (await (await fetch(url + '/continue')).json()).items;
    await wait(5300);
    const item = (await recents())[0];
    assert(item.position_ms > 0);
    const progress = url + '/progress/' + item.id;
    await page.locator('video').evaluate((v) => {
      v.pause();
      v.currentTime = 14;
    });
    await page.waitForFunction(
      async () => Math.abs((await (await fetch('/continue')).json()).items[0].position_ms - 14000) < 100,
    );
    await page.locator('#back').tap();
    await page.locator('#crumbs button').first().tap();
    await page.locator('.card').first().tap();
    await page.waitForFunction(() => document.querySelector('video').currentTime >= 10.9);
    assert(await page.locator('video').evaluate((v) => v.currentTime < 13));
    console.log('periodic / pause / seek / 14 → 11 s resume');
    const saved = await (await fetch(progress)).json();
    const other = await fetch(progress, {
      method: 'PUT',
      body: JSON.stringify({
        position_ms: 19000,
        duration_ms: 30000,
        expected_revision: saved.revision,
      }),
    });
    assert.equal(other.status, 200);
    await play();
    await wait(500);
    await page.locator('video').evaluate((v) => v.pause());
    await page
      .locator('#notice')
      .getByText(/其他设备/)
      .waitFor();
    await page.locator('#back').tap();
    assert.equal((await recents())[0].position_ms, 19000);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.locator('.folder').waitFor();
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    assert.deepEqual(errors, []);
    if (process.argv.includes('--hls')) await verifyHLS(browser, folder, src);
    assert.equal(hash(), before);
    console.log('409 protected / narrow layout / source intact');
  } finally {
    if (browser) await browser.close();
    if (child && child.exitCode === null) {
      const done = once(child, 'exit');
      child.kill();
      await done;
    }
    fs.rmSync(tmp, { recursive: true, force: true, maxRetries: 4, retryDelay: 150 });
  }
}
async function paired() {
  const origin = process.env.LITEPLAY_TEST_SERVER;
  assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(origin));
  const browser = await chromium.launch({ channel: 'chrome', args: ['--explicitly-allowed-ports=' + new URL(origin).port] });
  try {
    const page = await browser.newPage({ hasTouch: true, viewport: { width: 820, height: 1080 } });
    await page.goto(origin);
    await page.locator('#pair').waitFor();
    assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).colorScheme), 'light');
    const preview = process.env.LITEPLAY_ADMIN_PREVIEW;
    if (preview) {
      await page.setViewportSize({ width: 390, height: 844 });
      await page.screenshot({ path: path.join(preview, 'player-login.png') });
    }
    await page.locator('#code').fill(process.env.LITEPLAY_TEST_CODE);
    await page.locator('#pair button').tap();
    await page.locator('.video').waitFor();
    assert.equal(await page.evaluate(() => document.cookie), '');
    for (const width of [320, 390, 820]) {
      await page.setViewportSize({ width, height: 844 });
      assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
      if (preview && width === 390) await page.screenshot({ path: path.join(preview, 'player-mobile.png') });
    }
    await page.reload();
    await page.locator('.video').tap();
    await page.waitForFunction(() => document.querySelector('video').currentTime > 0.5);
    await page.locator('video').evaluate((v) => v.pause());
    await page.waitForFunction(() => document.getElementById('info').textContent.includes('已保存'));
    const signal = once(process.stdin, 'end');
    process.stdin.resume();
    process.stdout.write('1');
    await signal;
    await page.locator('#back').tap();
    await page.locator('#pair').waitFor();
    assert.equal(await page.evaluate(async () => (await fetch('/folders')).status), 401);
  } finally {
    await browser.close();
  }
}
(process.argv.includes('--pair') ? paired() : check()).catch((e) => {
  console.error(e);
  process.exitCode = 1;
});

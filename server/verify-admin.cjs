// 仅由 TestAdminBrowser 启动，连接临时回环服务。
const {chromium,webkit} = require('playwright');
const assert = require('node:assert/strict');
const path = require('node:path');

async function run() {
  const url = process.env.LITEPLAY_TEST_SERVER;
  assert.match(url, /^http:\/\/127\.0\.0\.1:\d+$/);
  // httptest 随机端口可能落在 Chrome 不安全端口名单（如 6666），显式放行本测试端口。
  const browser = process.env.LITEPLAY_ADMIN_WEBKIT === '1'
    ? await webkit.launch() : await chromium.launch({channel:'chrome',args:['--explicitly-allowed-ports='+new URL(url).port]});
  try {
    const page = await browser.newPage({viewport:{width:1400,height:930}});
    const errors = [];
    page.on('pageerror', err => errors.push(err.message));
    page.on('console', msg => { if (/content security policy/i.test(msg.text())) errors.push('CSP'); });
    const shot = async (name) => {
      if (process.env.LITEPLAY_ADMIN_PREVIEW) {
        await page.screenshot({path:path.join(process.env.LITEPLAY_ADMIN_PREVIEW,name+'.png'),fullPage:!['picker','directories'].includes(name)});
      }
    };
    page.setDefaultTimeout(15000);
    page.setDefaultNavigationTimeout(40000);
    await page.goto(url+'/admin/');
    await page.waitForSelector('#pin');
    const whole = process.env.LITEPLAY_WHOLE_TEST === 'true';
    if (!whole) await shot('login');
    await page.fill('#pin',process.env.LITEPLAY_ADMIN_PIN);
    await page.click('#auth button');
    await page.waitForSelector('.storageInfo');
    await page.reload();
    await page.waitForSelector('.storageInfo');
    assert.equal(await page.locator('.device').count(),3);
    await page.waitForFunction(()=>document.querySelector('#sampleTime').textContent.includes('采样'));
    await page.click('#explain');
    await page.waitForSelector('#aboutLive');
    await page.click('#close');
    await page.click('#health');
    await page.waitForSelector('#smart');
    await page.click('#close');
    if (whole) {
      await page.waitForFunction(()=>document.querySelector('#scanInfo').textContent.startsWith('5 个'));
      assert(await page.locator('#choose').isHidden());
      assert.match(await page.textContent('#currentDir'),/整盘模式/);
      assert.equal(await page.locator('#folderStats div').count(),5);
      const scan = page.waitForResponse(url+'/admin/api/scan');
      await page.click('#scan');
      assert.equal((await scan).status(),202);
      await page.waitForFunction(()=>document.querySelector('#scanInfo').textContent.startsWith('5 个'));
      await shot('whole');
      await page.setViewportSize({width:390,height:844});
      assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
      await shot('whole-mobile');
      assert.deepEqual(errors,[]);
      return;
    }
    const checkDir = path=>page.getByRole('checkbox',{name:'共享 '+path,exact:true}).check();
    const saveDirs = async count=>{
      const saved=page.waitForResponse(url+'/admin/api/sources');
      await page.click('#selectDir');
      assert.equal((await saved).status(),204);
      await page.waitForFunction(n=>document.querySelectorAll('#sources span').length===n,count);
      if (count) await page.waitForFunction(n=>document.querySelector('#scanInfo').textContent.startsWith(n+' 个'),count);
    };
    await page.click('#choose');
    await checkDir('电影');
    await checkDir('剧集');
    await page.locator('#directories button').filter({hasText:'收藏'}).click();
    await checkDir('收藏/演唱会');
    await page.click('#parent');
    await page.waitForSelector('#directories button');
    assert.equal(await page.locator('#chosen button').count(),3);
    assert.equal(await page.locator('#directories input:checked').count(),2);
    await page.setViewportSize({width:390,height:844});
    await shot('picker');
    await saveDirs(3);
    await page.reload();
    await page.waitForSelector('#sources span');
    assert.equal(await page.locator('#sources span').count(),3);
    await page.click('#choose');
    await page.getByRole('button',{name:'移除 剧集'}).click();
    await saveDirs(2);
    await page.setViewportSize({width:320,height:760});
    await page.click('#choose');
    await checkDir('收藏');
    assert.equal(await page.locator('#chosen button').count(),2);
    assert(await page.evaluate(()=>document.querySelector('dialog').scrollWidth<=document.querySelector('dialog').clientWidth));
    await page.click('#clearDirs');
    await page.click('#cancelDirs');
    assert.equal(await page.locator('#sources span').count(),2);
    await page.setViewportSize({width:1400,height:930});
    await page.click('#choose');
    await checkDir('剧集');
    await checkDir('纪录片');
    await shot('directories');
    await saveDirs(4);
    assert.equal(await page.locator('#folderStats div').count(),4);
    assert.equal(await page.locator('#formatStats div').count(),1);
    await page.click('#scan');
    await page.waitForFunction(()=>document.querySelector('#scanInfo').textContent.startsWith('4 个'));
    if (process.platform==='win32'||process.platform==='linux') {
      await page.waitForFunction(()=>document.querySelector('#cpu').textContent.includes('%'));
    }
    await page.waitForSelector('#toast',{state:'hidden'});
    const headers = {Authorization:'Bearer '+process.env.LITEPLAY_TEST_DEVICE};
    const list = await (await page.request.get(url+'/folders',{headers})).json();
    const dir = list.items.find(v=>v.name==='电影');
    const child = await (await page.request.get(url+'/folders?id='+dir.id,{headers})).json();
    const file = url+'/stream/'+child.items[0].id;
    assert.equal((await page.request.get(file,{headers})).status(),200);
    await page.waitForFunction(()=>Number(document.querySelector('#speed').textContent)>0);
    assert.equal(await page.textContent('#active'),'1 台活跃');
    assert.equal(await page.textContent('#viewers'),'我的手机');
    await shot('dashboard');
    await page.click('#more');
    await page.waitForSelector('#details');
    await page.click('#close');
    for (const width of [900,768,390,320]) {
      await page.setViewportSize({width,height:844});
      assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'overflow '+width);
      if(width===390) await shot('mobile');
    }
    await page.setViewportSize({width:390,height:844});
    await page.click('#add');
    await page.waitForSelector('#pairCode');
    assert.equal(await page.textContent('#target'),'127.0.0.1');
    await page.click('#cancel');
    await page.waitForSelector('#cancel',{state:'hidden'});
    await page.click('#renew');
    await page.waitForSelector('#cancel');
    const code=await page.textContent('#pairCode');
    assert(/^\d{6}$/.test(code));
    const res=await page.request.post(url+'/pair',{data:{name:'书房电视',code}});
    assert.equal(res.status(),201);
    const auth={Authorization:'Bearer '+(await res.json()).token};
    const folders=()=>page.request.get(url+'/folders',{headers:auth});
    assert.equal((await folders()).status(),200);
    await page.waitForSelector('dialog',{state:'hidden'});
    await page.waitForSelector('.device:nth-child(4)');
    await page.fill('#query','书房');
    assert.equal(await page.locator('.device').count(),1);
    await page.click('.rename');
    const name='<b>卧室电视</b>';
    await page.fill('#newName',name);
    await page.click('#confirm');
    await page.waitForFunction(n=>document.querySelector('.device strong').textContent===n,name);
    assert.equal(await page.locator('.device b').count(),0);
    await page.fill('#query','卧室');
    await page.click('.revoke');
    await page.click('#back');
    assert.equal((await folders()).status(),200);
    await page.click('.revoke');
    await page.click('#confirm');
    await page.waitForFunction(()=>document.querySelector('#count').textContent==='3');
    assert.equal((await folders()).status(),401);
    await page.click('#logout');
    await page.waitForSelector('#pin');
    await page.reload();
    await page.waitForSelector('#pin');
    assert.deepEqual(errors,[]);
  } finally { await browser.close(); }
}
run().catch(err=>{console.error(err);process.exitCode=1;});

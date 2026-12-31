const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const path=require('node:path');
const fs=require('node:fs');
const os=require('node:os');
async function run(){
  const url=process.env.LITEPLAY_TEST_SERVER;
  assert.match(url,/^https:\/\/127\.0\.0\.1:\d+$/);
  const browser=await chromium.launch({channel:'chrome',args:['--explicitly-allowed-ports='+new URL(url).port]});
  try{
    const page=await browser.newPage({ignoreHTTPSErrors:true,viewport:{width:1280,height:900}});
    const errors=[];
    page.setDefaultTimeout(9000);
    page.on('pageerror',e=>{console.error(e);errors.push(e.message)});
    const shot=async name=>{
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
      if(process.env.LITEPLAY_ADMIN_PREVIEW)await page.screenshot({fullPage:true,path:path.join(process.env.LITEPLAY_ADMIN_PREVIEW,name+'.png')});
    };
    page.on('console',msg=>{if(msg.type()==='error')console.log(msg.text())});
    await page.goto(url+'/admin/');
    assert.equal(page.url(),url+'/');
    await shot('panel-login');
    await page.fill('#pass','setup-password');
    await page.click('#enter');
    await page.fill('#next','only-for-testing');
    await page.fill('#again','only-for-testing');
    await page.click('#enter');
    await page.waitForSelector('#home');
    const visit=async name=>{
      if(['remote','disk','samba','transcode'].includes(name)){
        await page.click('nav a[href="#settings"]');
        await page.click('#systemTabs a[href="#'+name+'"]');
      }else await page.click('nav a[href="#'+name+'"]:visible');
      await page.waitForSelector('[data-page="'+name+'"]:visible');
      await page.waitForSelector('nav a[href="#'+(['disk','samba','remote','transcode'].includes(name)?'settings':name)+'"][aria-current]');
    };
    await page.waitForSelector('#dashboard');
    await page.waitForSelector('#percent:not(:empty)');
    await shot('panel');
    await visit('transcode');
    await page.waitForFunction(()=>document.querySelector('#encRate').value==='4');
    assert.equal(await page.inputValue('#encHeight'),'1080');
    await page.click('#encSave >> xpath=ancestor::details/summary');
    await page.fill('#encRate','3.8');
    await page.click('#encSave');
    await page.waitForFunction(()=>document.querySelector('#feedback').textContent.includes('设置已保存'));
    await page.click('#encSave >> xpath=ancestor::details/summary');
    if(await page.isEnabled('#encToggle')){
      await page.click('#encToggle');
      await page.waitForSelector('#encPause:visible');
      await page.click('#encPause');
      await page.waitForFunction(()=>document.querySelector('#encPause').textContent.includes('继续'));
      await page.click('#encPause');
    }
    await visit('library');
    await page.waitForFunction(()=>document.querySelector('#recycleItems').textContent.includes('回收站为空'));
    await page.waitForSelector('#scan:enabled');
    await page.click('#scan');
    await page.waitForSelector('#breakdown');
    await visit('devices');
    page.on('dialog',d=>d.accept());
    await page.click('#trashGrants button:text-is("允许删除")');
    await page.click('#trashGrants button:text-is("关闭删除权限")');
    await page.waitForSelector('#trashGrants button:text-is("允许删除")');
    await page.click('#add');
    await page.waitForSelector('#pairCode:not(:empty)');
    await page.click('#cancel');
    await page.waitForSelector('#cancel',{state:'hidden'});
    await page.click('#close');
    await visit('disk');
    await visit('samba');
    await visit('settings');
    await visit('remote');
    await page.waitForSelector('#saveRelay:enabled');
    await page.setInputFiles('#linkFile',process.env.LITEPLAY_TEST_BINDING);
    await page.selectOption('#relayMode','on');
    await page.fill('#relayLimit','15');
    await page.click('#saveRelay');
    await page.waitForFunction(()=>document.querySelector('#relayState').textContent==='等待连接');
    await page.reload();
    await page.waitForFunction(()=>document.querySelector('#relayLimit').value==='15');
    if(!await page.isVisible('#probe'))await page.click('#diagnostics>summary');
    await page.click('#probe');
    await page.waitForFunction(()=>document.querySelector('#testState').textContent==='未完成');
    await page.route('**/admin/api/relay-test',route=>route.fulfill({
      json:{status:'ok',bytes:4194304,mbps:9.5,firstMS:80}
    }));
    if(!await page.isVisible('#probe'))await page.click('#diagnostics>summary');
    await page.click('#probe');
    await page.waitForFunction(()=>document.querySelector('#probeSpeed').textContent==='9.50');
    await page.click('.diagnostic summary');
    await page.fill('#movieSize','12');
    await page.fill('#movieTime','120');
    assert.match(await page.textContent('#bitrate'),/13\.3 Mbps/);
    assert.match(await page.textContent('#bitrate'),/低于平均/);
    await page.fill('#movieSize','24');
    assert.match(await page.textContent('#bitrate'),/26\.7 Mbps.*低于平均/);
    await shot('panel-remote');
    await page.selectOption('#relayMode','off');
    await page.click('#saveRelay');
    await page.waitForFunction(()=>document.querySelector('#relayState').textContent==='已关闭');
    assert.equal(await page.locator('nav a:visible').count(),5);
    await visit('move');
    await page.click('#moveOptions>summary');
    await page.waitForFunction(()=>document.querySelector('#moveState').textContent==='已关闭');
    assert.match(await page.textContent('#moveDeps'),/中转已绑定/);
    assert.match(await page.textContent('#moveDeps'),/✓ 目标卷可写/);
    // 启用并设置独立额度（不复用每月播放上限输入框）。
    await page.check('#moveEnabled');
    await page.fill('#moveQuota','20');
    await page.selectOption('#moveMbps','10');
    await page.click('#saveMove');
    await page.waitForFunction(()=>document.querySelector('#moveState').textContent==='已开启');
    assert.equal(await page.inputValue('#relayLimit'),'15');
    assert.match(await page.textContent('#moveUsage'),/20\.00 GB/);
    // 签发一次性绑定文件：只下载，页面永不回显秘密。
    await page.click('#legacyBind>summary');
    await page.fill('#moveAlias','公司电脑');
    const [download]=await Promise.all([page.waitForEvent('download'),page.click('#moveBind')]);
    assert.equal(download.suggestedFilename(),'liteplay-binding.lpmove');
    const bindingPath=path.join(os.tmpdir(),'lp-move-binding-'+Date.now()+'.lpmove');
    await download.saveAs(bindingPath);
    const binding=JSON.parse(fs.readFileSync(bindingPath,'utf8'));
    assert.ok(binding.enrollment&&binding.secret&&binding.fingerprint);
    assert.ok((await page.textContent('#moveFingerprint')).includes(binding.fingerprint));
    assert.equal(await page.evaluate(s=>document.body.innerText.includes(s),binding.secret),false);
    fs.unlinkSync(bindingPath);
    // 待兑换可见并可作废。
    await page.waitForSelector('#moveEnrollments button[data-enrollment]');
    assert.match(await page.textContent('#moveEnrollments'),/公司电脑/);
    await page.click('#moveEnrollments button[data-enrollment]');
    await page.waitForSelector('#moveEnrollments button[data-enrollment]',{state:'detached'});
    // 接收队列与清理暂存空状态。
    assert.match(await page.textContent('#moveBatches'),/暂无接收批次/);
    assert.match(await page.textContent('#moveStaging'),/没有需要清理的暂存/);
    // 媒体刷新与停止接收。
    await page.click('#moveRecords>summary');
    // 模拟旧版残留和不可清理的活动断点，验证容量、操作范围和清理后刷新。
    const stagingPattern='**/admin/api/move-status';
    const maintenancePattern='**/admin/api/move-maintenance';
    let cleaned=false;
    await page.route(stagingPattern,async route=>{
      const response=await route.fetch();
      const info=await response.json();
      info.batches=['cancelled','paused','transferring','failed'].map((state,i)=>({
        id:'task-'+i,mode:'copy',state,files:1,published:0,totalBytes:700<<20,
        durableBytes:(i===0?367:1)<<20,stagingBytes:i===0?(cleaned?0:367<<20):1<<20,
        stagingExpires:i>1?Date.now()+86400000:0,protectBytes:0,updated:Date.now()
      }));
      info.stagingBytes=(cleaned?3:370)<<20;
      await route.fulfill({response,json:info});
    });
    await page.route(maintenancePattern,async route=>{
      assert.deepEqual(route.request().postDataJSON(),{batch:'task-0',action:'cleanup-staging'});
      cleaned=true;
      await route.fulfill({status:204});
    });
    await page.click('#refresh');
    const clearOld='#moveStaging button[data-batch="task-0"]';
    await page.waitForSelector(clearOld);
    assert.match(await page.textContent('#moveStagingUsage'),/370\.0 MB/);
    assert.match(await page.textContent('#moveStaging'),/367\.0 MB/);
    assert.equal(await page.locator('#moveStaging button').count(),2);
    assert.equal(await page.locator('#moveStaging button[data-batch="task-3"]').count(),1);
    await page.click(clearOld);
    await page.waitForSelector(clearOld,{state:'detached'});
    assert.match(await page.textContent('#moveStagingUsage'),/3\.0 MB/);
    await page.unroute(stagingPattern);
    await page.unroute(maintenancePattern);
    await page.click('#moveScan');
    await page.waitForFunction(()=>document.querySelector('#moveScanHint').textContent.length>0);
    await page.click('#stopMove');
    await page.waitForFunction(()=>document.querySelector('#moveState').textContent==='已关闭');
    await shot('panel-move');
    await page.route('**/host/relay-status',route=>route.fulfill({json:{online:true,bound:true,enabled:true,used:0,limit:15}}));
    await page.click('#refresh');
    await page.click('#quickEnable');
    await page.waitForSelector('#computerCode');
    for(const id of ['moveOptions','moveRecords','legacyBind']) await page.click('#'+id+'>summary');
    await page.evaluate(()=>window.scrollTo(0,0));
    await page.waitForSelector('#feedback',{state:'hidden'});
    for(const width of [320,375,1280]){
      await page.setViewportSize({width,height:820});
      await shot('ready-'+width);
    }
    await page.fill('#computerCode','1234 5678');
    const pairRequest=page.waitForRequest('**/admin/api/move-desktop');
    await page.click('#approveComputer');
    assert.equal((await pairRequest).postDataJSON().pairCode,'12345678');
    await page.waitForFunction(()=>document.querySelector('#feedback').textContent.includes('没有找到此配对码'));
    await page.fill('#computerCode','1234 5678');
    await page.route('**/admin/api/move-desktop',route=>route.fulfill({json:{fingerprint:'1111-2222-3333-4444'}}));
    await page.click('#approveComputer');
    await page.waitForFunction(()=>document.querySelector('#pairHint').textContent.includes('1111-2222-3333-4444'));
    assert.equal(await page.inputValue('#computerCode'),'');
    assert.equal(await page.isVisible('#pairBox'),false);
    assert.equal(await page.isVisible('#pairHint'),true);
    await page.click('#showPair');
    assert.equal(await page.isVisible('#computerCode'),true);
    await page.unroute('**/admin/api/move-desktop');
    await page.goto(url+'/admin');
    assert.equal(page.url(),url+'/');
    await page.waitForSelector('#dashboard');
    for(const width of [375,320,768]){
      await page.setViewportSize({width,height:760});
      await visit('overview');
      await shot('panel-small-'+width);
      await visit('devices');
      await shot('devices-'+width);
      await visit('library');
      await shot('library-'+width);
      await visit('remote');
      await shot('remote-'+width);
      await visit('transcode');
      await shot('transcode-'+width);
      assert.equal(await page.isVisible('#moveCard'),false);
      await visit('move');
      assert.equal(await page.isVisible('#moveCard'),true);
      await shot('move-'+width);
      await visit('settings');
      await shot('settings-'+width);
      await page.click('#systemTabs a[href="#disk"]');
      await page.waitForSelector('#disks');
      await shot('disk-'+width);
      await page.click('#systemTabs a[href="#samba"]');
      await page.waitForSelector('#scope');
      await shot('samba-'+width);
    }
    await page.route('**/host/status',async route=>{
      const response=await route.fetch();
      await route.fulfill({response,json:{...await response.json(),running:false,mounted:false}});
    });
    await page.click('#refresh');
    await page.click('nav a[href="#overview"]');
    await page.waitForSelector('#offline');
    await page.click('#offline a[href="#disk"]');
    await page.waitForSelector('#mount:enabled');
    await visit('settings');
    await page.waitForSelector('#update:enabled');
    await page.click('#signOut');
    await page.waitForSelector('#pass');
    await page.reload();
    await page.waitForSelector('#pass');
    assert.deepEqual(errors,[]);
  }finally{await browser.close();}
}
run().catch(e=>{console.error(e);process.exitCode=1;});

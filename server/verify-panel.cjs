const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const path=require('node:path');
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
      await page.click('nav a[href="#'+name+'"]:visible');
      await page.waitForSelector('[data-page="'+name+'"]:visible');
    };
    await page.waitForSelector('#dashboard');
    await page.waitForSelector('#percent:not(:empty)');
    await shot('panel');
    await visit('library');
    await page.waitForSelector('#scan:enabled');
    await page.click('#scan');
    await page.waitForSelector('#breakdown');
    await visit('devices');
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
    page.on('dialog',d=>d.accept());
    await page.click('#saveRelay');
    await page.waitForFunction(()=>document.querySelector('#relayState').textContent==='等待连接');
    await page.reload();
    await page.waitForFunction(()=>document.querySelector('#relayLimit').value==='15');
    await page.click('#probe');
    await page.waitForFunction(()=>document.querySelector('#testState').textContent==='未完成');
    await page.route('**/admin/api/relay-test',route=>route.fulfill({
      json:{status:'ok',bytes:4194304,mbps:9.5,firstMS:80}
    }));
    await page.click('#probe');
    await page.waitForFunction(()=>document.querySelector('#probeSpeed').textContent==='9.50');
    await page.click('summary');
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

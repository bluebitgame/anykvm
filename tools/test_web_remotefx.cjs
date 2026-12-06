const fs=require('fs'),http=require('http'),path=require('path');
const artifacts=path.resolve(process.env.ANYKVM_WEB_REMOTEFX_ARTIFACTS||path.join(__dirname,'../build/web-remotefx'));
const {chromium}=require(process.env.ANYKVM_TEST_PLAYWRIGHT||path.join(artifacts,'playwright/package'));
const root=path.resolve(__dirname,'../internal/wsmedia/web');
const server=http.createServer((req,res)=>{
  const name=req.url==='/fixtures.json'?path.join(artifacts,'fixtures.json'):path.join(root,req.url==='/'?'index.html':req.url.split('?')[0]);
  fs.readFile(name,(e,b)=>{if(e){res.writeHead(404);res.end();return;}res.setHeader('Content-Type',name.endsWith('.js')?'text/javascript':name.endsWith('.wasm')?'application/wasm':name.endsWith('.json')?'application/json':'text/html');res.end(b);});
});
(async()=>{await new Promise(r=>server.listen(0,'127.0.0.1',r));let browser;
try{
 const args=process.env.ANYKVM_TEST_CHROMIUM_ARGS?JSON.parse(process.env.ANYKVM_TEST_CHROMIUM_ARGS):['--ignore-gpu-blocklist','--use-angle='+(process.env.ANYKVM_TEST_ANGLE||'swiftshader'),'--enable-unsafe-swiftshader'];
 browser=await chromium.launch({headless:true,...(process.env.ANYKVM_TEST_CHROMIUM_CHANNEL?{channel:process.env.ANYKVM_TEST_CHROMIUM_CHANNEL}:{}),args});
 const page=await browser.newPage();page.on('console',m=>console.log('browser:',m.text()));page.on('pageerror',e=>console.log('pageerror:',e.message));
 await page.goto(`http://127.0.0.1:${server.address().port}/fixtures.json`);
 const result=await page.evaluate(async ({schedule,timing,entropy})=>{
   const {RemoteFXPlayer}=await import('/remotefx.js');
   const cases=await (await fetch('/fixtures.json')).json();
   let draws=0,lastInfo;const player=await RemoteFXPlayer.create((_,info)=>{draws++;lastInfo=info;},e=>{throw e},{schedule,timing,entropy});const consume=bytes=>{player.consume(bytes);player.presentPending();};const gl=player.gpu.gl;
   const ext=gl.getExtension('WEBGL_debug_renderer_info');const renderer=ext?gl.getParameter(ext.UNMASKED_RENDERER_WEBGL):gl.getParameter(gl.RENDERER);
   const decode=s=>Uint8Array.from(atob(s),c=>c.charCodeAt(0));
   const check=(name,w,h,expected)=>{const got=new Uint8Array(expected.length);gl.bindFramebuffer(gl.FRAMEBUFFER,null);gl.readPixels(0,0,w,h,gl.RGBA,gl.UNSIGNED_BYTE,got);for(let y=0;y<h;y++)for(let x=0;x<w;x++)for(let c=0;c<4;c++){const a=(y*w+x)*4+c,b=((h-1-y)*w+x)*4+c;if(got[b]!==expected[a])throw Error(`${name} pixel(${x},${y}) channel${c}: ${got[b]} != ${expected[a]}`);}};
   for(const test of cases){consume(decode(test.Wire));check(test.Name,test.Width,test.Height,decode(test.RGBA));}
   let gpuTiming=null;if(timing){await new Promise(resolve=>setTimeout(resolve,30));gpuTiming=lastInfo.timing;if(player.gpuTimerAvailable&&(!gpuTiming.gpuQueries||gpuTiming.gpuResolved!==gpuTiming.gpuQueries||gpuTiming.gpuInvalid))throw Error('GPU timer queries did not produce valid completed results');}
   const join=(...parts)=>{const b=new Uint8Array(parts.reduce((n,p)=>n+p.length,0));let i=0;for(const p of parts){b.set(p,i);i+=p.length;}return b;};
   const u16=(...a)=>{const b=new Uint8Array(a.length*2),v=new DataView(b.buffer);a.forEach((n,i)=>v.setUint16(i*2,n,true));return b;};
   const u32=(...a)=>{const b=new Uint8Array(a.length*4),v=new DataView(b.buffer);a.forEach((n,i)=>v.setUint32(i*4,n,true));return b;};
   const cmd=(k,b)=>join(u16(k,0),u32(8+b.length),b);
   const envelope=(commands,id=2)=>join(decode(cases.at(-1).Wire).subarray(0,16),cmd(11,u32(0,id)),commands,cmd(12,u32(id)));
   let expected=decode(cases.at(-1).RGBA);
   const fill=(r,rgb)=>{for(let y=r[1];y<r[3];y++)for(let x=r[0];x<r[2];x++)expected.set([...rgb,255],(y*67+x)*4);};
   const copy=(r,points)=>{const saved=expected.slice();for(const p of points)for(let y=0;y<r[3]-r[1];y++)for(let x=0;x<r[2]-r[0];x++)expected.set(saved.subarray(((r[1]+y)*67+r[0]+x)*4,((r[1]+y)*67+r[0]+x)*4+4),((p[1]+y)*67+p[0]+x)*4);};
   fill([2,3,12,13],[45,21,9]);copy([2,3,12,13],[[5,7],[20,20]]);
   consume(envelope(join(cmd(4,join(u16(1),new Uint8Array([9,21,45,0]),u16(1,2,3,12,13))),cmd(5,u16(1,1,2,3,12,13,2,5,7,20,20)))));
   check('fill-overlapping-multi-copy',67,65,expected);
   const saved=expected.slice();fill([5,7,15,17],[0,0,0]);for(let y=0;y<10;y++)for(let x=0;x<10;x++)expected.set(saved.subarray(((7+y)*67+5+x)*4,((7+y)*67+5+x)*4+4),((1+y)*67+1+x)*4);
   consume(envelope(join(cmd(6,join(u16(1),new Uint8Array(8),u16(3,5,7,15,17))),cmd(4,join(u16(1),new Uint8Array(4),u16(1,5,7,15,17))),cmd(7,u16(3,1,1,1,1)),cmd(8,u16(3))),3));
   check('independent-cache-copy-and-eviction',67,65,expected);
   consume(envelope(join(cmd(9,join(u16(2,8,8),new Uint8Array([0x20]))),cmd(4,join(u16(2),new Uint8Array([11,22,33,0]),u16(1,0,0,8,8))),cmd(0x17,join(u16(2,0),u32(5,6,30,20))),cmd(10,u16(1))),4));
   expected=new Uint8Array(67*65*4);for(let i=3;i<expected.length;i+=4)expected[i]=255;fill([5,6,35,26],[33,22,11]);check('scaled-mapping-and-surface-deletion',67,65,expected);
   const reset=(w,h)=>{const b=new Uint8Array(332);b.set(u32(w,h));return cmd(14,b);};
   const raw=(id,r,pixels)=>cmd(1,join(u16(id,0),new Uint8Array([0x21]),u16(...r),u32(pixels.length),pixels));
   const pixels=new Uint8Array(3*3*4);for(let i=0;i<pixels.length;i+=4)pixels.set([i,255-i,71,0],i);
   consume(envelope(join(reset(8,8),cmd(15,join(u16(2,0),u32(0,0))),raw(2,[1,2,4,5],pixels)),5));
   expected=new Uint8Array(8*8*4);for(let i=0;i<expected.length;i+=4)expected.set([33,22,11,255],i);
   for(let y=0;y<3;y++)for(let x=0;x<3;x++){const i=(y*3+x)*4;expected.set([71,pixels[i+1],pixels[i],255],((y+2)*8+x+1)*4);}
   check('raw-xrgb-update-and-reset-preserves-surface',8,8,expected);
   const savedSmall=expected.slice();consume(envelope(join(reset(10,9),cmd(15,join(u16(2,0),u32(1,1)))),6));
   expected=new Uint8Array(10*9*4);for(let i=3;i<expected.length;i+=4)expected[i]=255;
   for(let y=0;y<8;y++)for(let x=0;x<8;x++)expected.set(savedSmall.subarray((y*8+x)*4,(y*8+x)*4+4),((y+1)*10+x+1)*4);
   check('desktop-resize-and-offset-mapping',10,9,expected);
   const fresh=envelope(join(reset(3,4),cmd(9,join(u16(1,2,3),new Uint8Array([0x20]))),cmd(15,join(u16(1,0),u32(1,1))),cmd(4,join(u16(1),new Uint8Array([8,9,10,0]),u16(1,0,0,2,3)))),7);
   new DataView(fresh.buffer).setBigUint64(0,999n,true);consume(fresh);
   expected=new Uint8Array(3*4*4);for(let i=3;i<expected.length;i+=4)expected[i]=255;
   for(let y=1;y<4;y++)for(let x=1;x<3;x++)expected.set([10,9,8,255],(y*3+x)*4);
   check('new-stream-epoch-clears-old-surfaces',3,4,expected);if(player.gpu.surfaces.has(2))throw Error('Old epoch surface survived');
   // Exercise the application's cross-canvas presentation over separate
   // refreshes. Direct GL readPixels between frames masks the legacy D3D11
   // opaque-Canvas2D snapshot bug, so this section reads only the display.
   const display=document.createElement('canvas');display.width=64;display.height=64;
   const displayContext=display.getContext('2d',{alpha:true,desynchronized:false});
   player.draw=canvas=>{draws++;displayContext.drawImage(canvas,0,0);};
   for(let index=0;index<32;index++){
     const rgb=[index*7%256,index*11%256,index*13%256];
     const setup=index===0?join(reset(64,64),cmd(9,join(u16(1,64,64),new Uint8Array([0x20]))),cmd(15,join(u16(1,0),u32(0,0)))):new Uint8Array();
     const packet=envelope(join(setup,cmd(4,join(u16(1),new Uint8Array([rgb[2],rgb[1],rgb[0],0]),u16(1,0,0,64,64)))),index+8);
     new DataView(packet.buffer).setBigUint64(0,1000n,true);consume(packet);
     const pixels=displayContext.getImageData(0,0,64,64).data;
     for(let offset=0;offset<pixels.length;offset+=4)for(let c=0;c<4;c++)if(pixels[offset+c]!==[...rgb,255][c])throw Error(`display frame ${index} retained stale pixels`);
     await new Promise(resolve=>requestAnimationFrame(resolve));
   }
   player.close();return {cases:cases.length+38,draws,renderer,gpuTiming};
 },{schedule:process.env.ANYKVM_TEST_RFX_SCHEDULE||'receive',timing:process.env.ANYKVM_TEST_RFX_TIMING==='1',entropy:process.env.ANYKVM_TEST_RFX_ENTROPY||'auto'});
 fs.writeFileSync(path.join(artifacts,process.env.ANYKVM_TEST_RESULT||'browser-parity.json'),JSON.stringify(result,null,2));console.log(JSON.stringify(result));
}finally{await browser?.close();server.close();}})().catch(e=>{console.error(e);process.exitCode=1;});

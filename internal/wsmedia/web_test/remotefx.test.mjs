import test from 'node:test';
import assert from 'node:assert/strict';
import { RemoteFXPlayer } from '../web/remotefx.js';

function setup(options={}) {
  const events=new Map(),calls=[],ticks=[];globalThis.requestAnimationFrame=f=>{ticks.push(f);return ticks.length;};
  const gpu={canvas:{addEventListener:(k,v)=>events.set(k,v)},width:640,height:480,current:0,snapshot:0,
    reset(w,h){calls.push(['reset',w,h]);this.width=w;this.height=h;this.current=0;this.snapshot=0;},
    close:()=>calls.push(['close']),present:()=>calls.push(['legacy-present']),
    fill(id,bgr){this.current=bgr[0];calls.push(['fill',bgr[0]]);},
    stagePresentation(){this.snapshot=this.current;calls.push(['stage',this.snapshot]);},
    submit:()=>calls.push(['submit']),presentStaged(){calls.push(['present',this.snapshot]);}};
  const errors=[],player=new RemoteFXPlayer(gpu,{},(_,info)=>calls.push(['draw',info.frameID,info.timing]),e=>errors.push(e.message),options);
  return {player,gpu,events,calls,ticks,errors};
}
function join(...parts){const out=new Uint8Array(parts.reduce((n,p)=>n+p.length,0));let i=0;for(const p of parts){out.set(p,i);i+=p.length;}return out;}
function command(kind,body){const out=new Uint8Array(8+body.length),v=new DataView(out.buffer);v.setUint16(0,kind,true);v.setUint32(4,out.length,true);out.set(body,8);return out;}
function begin(id){const b=new Uint8Array(8);new DataView(b.buffer).setUint32(4,id,true);return command(11,b);}
function end(id){const b=new Uint8Array(4);new DataView(b.buffer).setUint32(0,id,true);return command(12,b);}
function fill(color){const b=new Uint8Array(16),v=new DataView(b.buffer);v.setUint16(0,1,true);b[2]=color;v.setUint16(6,1,true);v.setUint16(12,1,true);v.setUint16(14,1,true);return command(4,b);}
function envelope(...commands){const h=new Uint8Array(16);new DataView(h.buffer).setBigUint64(0,1n,true);return join(h,...commands);}
function packet(id,color=0){return envelope(begin(id),fill(color),end(id));}
const draws=calls=>calls.filter(x=>x[0]==='draw').map(x=>x[1]);

test('RemoteFX applies every update immediately and coalesces only completed display frames',()=>{
  const {player,ticks,calls}=setup();player.push(packet(1,10));player.push(packet(2,20));
  assert.deepEqual(calls.filter(x=>x[0]==='fill'),[['fill',10],['fill',20]]);
  assert.deepEqual(calls.filter(x=>x[0]==='stage'),[['stage',10],['stage',20]]);
  assert.equal(draws(calls).length,0);assert.equal(ticks.length,1);ticks.shift()();assert.deepEqual(draws(calls),[2]);
  assert.equal(player.bytes,0);assert.equal(player.queue.length,0);assert.equal(player.takeDiagnostics().superseded,1);
});
test('legacy comparison mode retains decode inside each refresh',()=>{
  const {player,ticks,calls}=setup({schedule:'legacy'});player.push(packet(1));player.push(packet(2));
  assert.equal(calls.some(x=>x[0]==='fill'),false);ticks.shift()();ticks.shift()();assert.deepEqual(draws(calls),[1,2]);
});
test('a later partial frame cannot change the pending complete display',()=>{
  const {player,gpu,calls}=setup();player.push(packet(1,10));player.push(envelope(begin(2),fill(20)));
  assert.equal(gpu.current,20);assert.equal(gpu.snapshot,10);player.presentPending();assert.deepEqual(draws(calls),[1]);
  assert.deepEqual(calls.filter(x=>x[0]==='present'),[['present',10]]);
  player.push(envelope(end(2)));player.presentPending();assert.deepEqual(draws(calls),[1,2]);
});
test('multiple frame endings in one packet snapshot their own command state',()=>{
  const {player,calls,ticks}=setup();player.push(envelope(begin(1),fill(10),end(1),begin(2),fill(20),end(2)));
  assert.deepEqual(calls.filter(x=>x[0]==='stage'),[['stage',10],['stage',20]]);ticks.shift()();assert.deepEqual(draws(calls),[2]);
});
test('RemoteFX malformed input and message limits request JPEG once',()=>{
  const a=setup();a.player.push(new Uint8Array(1));a.player.push(new Uint8Array(1));assert.equal(a.errors.length,1);assert.equal(a.player.closed,true);
  const b=setup();b.player.push(new Uint8Array(16*1024*1024+1));assert.equal(b.errors.length,1);
});
test('RemoteFX context loss cancels already submitted but undisplayed work',()=>{
  const {player,events,ticks,calls,errors}=setup();player.push(packet(1));let prevented=false;
  events.get('webglcontextlost')({preventDefault(){prevented=true;}});ticks.shift()();
  assert.equal(prevented,true);assert.equal(errors.length,1);assert.deepEqual(draws(calls),[]);
});
test('asynchronous GPU device loss cancels pending deltas and requests JPEG once',()=>{
  const {player,gpu,ticks,calls,errors}=setup();player.push(packet(1));
  gpu.onFatal(Error('Device lost'));gpu.onFatal(Error('Repeated loss'));player.push(packet(2));ticks.shift()();
  assert.deepEqual(errors,['Device lost']);assert.deepEqual(draws(calls),[]);assert.equal(player.closed,true);
  assert.equal(calls.filter(x=>x[0]==='close').length,1);
});
test('RemoteFX reconnect ignores stale refresh callbacks and presents the new epoch',()=>{
  const {player,ticks,calls}=setup();player.push(packet(1));player.reset();player.push(packet(9));
  ticks.shift()();assert.deepEqual(draws(calls),[]);ticks.shift()();assert.deepEqual(draws(calls),[9]);
});
test('frame bursts keep one pending display without dropping incremental commands',()=>{
  const {player,ticks,calls}=setup();for(let id=1;id<=1000;id++)player.push(packet(id));
  assert.equal(calls.filter(x=>x[0]==='fill').length,1000);assert.equal(ticks.length,1);assert.equal(player.bytes,0);
  ticks.shift()();assert.deepEqual(draws(calls),[1000]);assert.equal(player.takeDiagnostics().superseded,999);
});
test('timing is optional and separates processing from presentation wait',()=>{
  const {player,ticks,calls}=setup({timing:true});player.push(packet(1));const timing=player.pendingFrame.timing;
  assert.ok(timing.processingMs>=0);assert.ok(timing.snapshotSubmitMs>=0);assert.equal(timing.gpuTimerAvailable,false);
  ticks.shift()();assert.ok(timing.presentationWaitMs>=0);assert.equal(calls.find(x=>x[0]==='draw')[2],timing);
});
test('staging failures close resources and request JPEG instead of showing partial pixels',()=>{
  const {player,gpu,errors,calls}=setup();gpu.stagePresentation=()=>{throw Error('GPU allocation failed');};player.push(packet(1));
  assert.deepEqual(errors,['GPU allocation failed']);assert.deepEqual(draws(calls),[]);assert.equal(player.closed,true);
});

import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { loadEntropy } from '../web/remotefx-entropy.js';
import { RemoteFXPlayer } from '../web/remotefx.js';

function files(t, reject=()=>false) {
  const fetched=[];
  t.mock.method(globalThis,'fetch',async url=>{
    const name=new URL(url).pathname.split('/').at(-1);fetched.push(name);
    if(reject(name))return {ok:false};
    const bytes=readFileSync(new URL('../web/'+name,import.meta.url));
    return {ok:true,arrayBuffer:async()=>bytes.buffer.slice(bytes.byteOffset,bytes.byteOffset+bytes.byteLength)};
  });
  return fetched;
}
test('SIMD module failure falls back to per-tile scalar with the same bounded ABI',async t=>{
  const fetched=files(t,name=>name==='remotefx-simd.wasm');const decoder=await loadEntropy();
  assert.equal(decoder.kind,'scalar');assert.equal(typeof decoder.exports.fx_tile,'function');assert.equal(decoder.exports.fx_tiles,undefined);
  assert.equal(decoder.exports.memory.buffer.byteLength,2*1024*1024);
  assert.deepEqual(fetched,['remotefx-simd.wasm','remotefx.wasm']);
});
test('unsupported SIMD validation selects scalar without instantiating SIMD',async t=>{
  files(t);const validate=WebAssembly.validate.bind(WebAssembly);
  const simd=readFileSync(new URL('../web/remotefx-simd.wasm',import.meta.url));
  t.mock.method(WebAssembly,'validate',bytes=>bytes.byteLength===simd.byteLength?false:validate(bytes));
  assert.equal((await loadEntropy()).kind,'scalar');
});
test('explicit scalar and the old URL alias use the same single-tile implementation',async t=>{
  const fetched=files(t);const decoder=await loadEntropy('legacy');
  assert.equal(decoder.kind,'scalar');assert.equal(typeof decoder.exports.fx_tile,'function');
  assert.deepEqual(fetched,['remotefx.wasm']);
  await assert.rejects(loadEntropy('invalid'),/Unknown/);
});

function join(...parts){const out=new Uint8Array(parts.reduce((n,p)=>n+p.length,0));let i=0;for(const p of parts){out.set(p,i);i+=p.length;}return out;}
function ints(n,...values){const a=new Uint8Array(n*values.length),v=new DataView(a.buffer);values.forEach((x,i)=>n===2?v.setUint16(n*i,x,true):v.setUint32(n*i,x,true));return a;}
const u16=(...a)=>ints(2,...a),u32=(...a)=>ints(4,...a),command=(kind,b)=>join(u16(kind,0),u32(8+b.length),b);
test('65 tiles use the same per-tile decoder and ordered upload path',async t=>{
  files(t);const decoder=await loadEntropy('simd'),native=decoder.exports;let calls=0;
  const wasm={...native,fx_tile(...args){calls++;return native.fx_tile(...args);}};
  // Compact Go-generated classic RLGR1 tile with three encoded components.
  const tables=Buffer.from('1111111111','hex'),mode=1,tile=Buffer.from('w8ofAAAAAAAAAAAAAAQABAAEAAAACAgAAAgIAAAICA==','base64');
  assert.ok(tile);const tiles=join(...Array.from({length:65},()=>tile)),block=new Uint8Array(22+tables.length+tiles.length),view=new DataView(block.buffer);
  view.setUint16(0,0xccc7,true);view.setUint32(2,block.length,true);view.setUint16(8,0xcac2,true);view.setUint16(12,mode<<10,true);block[14]=tables.length/5;block[15]=64;view.setUint16(16,65,true);view.setUint32(18,tiles.length,true);block.set(tables,22);block.set(tiles,22+tables.length);
  const errors=[],batches=[],uploads=[],ticks=[],surfaces=new Map();const before=globalThis.requestAnimationFrame;globalThis.requestAnimationFrame=fn=>{ticks.push(fn);return ticks.length;};t.after(()=>{if(before)globalThis.requestAnimationFrame=before;else delete globalThis.requestAnimationFrame;});
  const gpu={canvas:{addEventListener(){}},width:64,height:64,reset(){surfaces.clear();},size(w,h){this.width=w;this.height=h;},create(id,w,h){surfaces.set(id,{w,h});},surface:id=>surfaces.get(id),rect:(s,r)=>r,
    upload(slot){uploads.push(slot);},batch(n,id,instances){batches.push(n);assert.equal(instances.length/7,n);},stagePresentation(){},submit(){},presentStaged(){},close(){}};
  const header=new Uint8Array(16);new DataView(header.buffer).setBigUint64(0,1n,true);
  const body=join(u16(1,3),new Uint8Array([32]),u16(0,0,64,64),u32(block.length),block);
  const player=new RemoteFXPlayer(gpu,wasm,()=>{},e=>errors.push(e.message),{entropyKind:'simd'});
  player.push(join(header,command(9,join(u16(1,64,64),new Uint8Array([32]))),command(11,u32(0,1)),command(1,body),command(12,u32(1))));
  assert.deepEqual(errors,[]);assert.equal(calls,65);assert.deepEqual(uploads,[...Array.from({length:64},(_,i)=>i),0]);assert.deepEqual(batches,[64,1]);assert.equal(ticks.length,1);ticks[0]();player.close();
});

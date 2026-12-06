import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { ProgressiveDecoder } from '../web/remotefx-progressive.js';

const join=(...p)=>Uint8Array.from(p.flatMap(x=>[...x]));
const u16=n=>Uint8Array.of(n&255,n>>>8&255);
const u32=n=>Uint8Array.of(n&255,n>>>8&255,n>>>16&255,n>>>24&255);
const block=(kind,body)=>join(u16(kind),u32(6+body.length),body);
const quality=bits=>Uint8Array.of(50,...Array(15).fill(bits|bits<<4));
const first=()=>join(u16(0xccc6),u32(35),[0,0,0],u16(0),u16(0),[0,0],u16(4),u16(4),u16(4),u16(0),new Uint8Array(12));
function upgrade(level){
  return join(u16(0xccc7),u32(59),[0,0,0],u16(0),u16(0),[level],
    u16(3),u16(8),u16(3),u16(8),u16(3),u16(8),new Uint8Array(33));
}
function bitmap(context,tile,extra=new Uint8Array()){
  const region=join([64],u16(1),[1,extra.length/16,0],u16(1),u32(tile.length),
    u16(0),u16(0),u16(64),u16(64),new Uint8Array(5).fill(0x66),extra,tile);
  const data=join(block(0xccc3,join([0],u16(64),[1])),block(0xccc1,join(u32(1),u16(1))),block(0xccc4,region),block(0xccc2,[]));
  return join(u16(1),u16(9),u32(context),[0x20],u32(data.length),data);
}
async function decoder(){
  const {instance}=await WebAssembly.instantiate(readFileSync(new URL('../web/progressive.wasm',import.meta.url)),{});
  return new ProgressiveDecoder(instance.exports);
}

for(const packed16 of [false,true]) test(`Progressive tile history crosses codec contexts and survives owner deletion, packed16=${packed16}`,async()=>{
  const d=await decoder();let uploads=0;
  const gpu={progressivePacked16:packed16,surface:()=>({w:64,h:64}),batchProgressive(){},uploadProgressive(slot,p){
    assert.equal(p.length,16384);assert.ok(p.every(v=>v===0));uploads++;
  }};
  d.update(bitmap(10,first(),quality(2)),gpu);const bytes=d.bytes;
  d.update(bitmap(20,upgrade(0),quality(1)),gpu);
  d.deleteContext(1,10);
  d.update(bitmap(30,upgrade(255)),gpu);
  assert.equal(d.bytes,bytes,'codec contexts duplicated tile state');
  // A new FIRST replaces the previous progressive chunk state for this tile.
  d.update(bitmap(40,first(),quality(2)),gpu);
  d.update(bitmap(50,upgrade(0),quality(1)),gpu);
  assert.equal(uploads,5);
  d.remove(1);assert.equal(d.bytes,0,'surface destruction leaked progressive state');
});

test('Progressive upgrade still requires a previously decoded first tile',async()=>{
  const d=await decoder();
  const gpu={surface:()=>({w:64,h:64}),batchProgressive(){},uploadProgressive(){assert.fail('invalid upgrade was uploaded');}};
  assert.throws(()=>d.update(bitmap(20,upgrade(255)),gpu),/entropy\/state decode failed/);
  d.remove(1);assert.equal(d.bytes,0);
});

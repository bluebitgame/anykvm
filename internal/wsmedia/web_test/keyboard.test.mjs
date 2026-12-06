import test from 'node:test';
import assert from 'node:assert/strict';
import { Keyboard } from '../web/keyboard.js';

function setup(t, apple=true) {
  const previous=Object.getOwnPropertyDescriptor(globalThis,'navigator');
  Object.defineProperty(globalThis,'navigator',{configurable:true,value:{userAgent:apple?'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_7)':'Mozilla/5.0 (Windows NT 10.0)'}});
  t.after(()=>{if(previous)Object.defineProperty(globalThis,'navigator',previous);else delete globalThis.navigator});
  const target={contains:()=>false,addEventListener(){},removeEventListener(){}};
  globalThis.document={activeElement:target};
  globalThis.window={addEventListener(){},removeEventListener(){}};
  const sent=[];
  const keyboard=new Keyboard(target,bytes=>sent.push([bytes[1]===1,new TextDecoder().decode(bytes.subarray(2))]));
  const event=(code,options={})=>({code,metaKey:true,repeat:false,preventDefault(){},stopPropagation(){},...options});
  return {keyboard,sent,down:(code,options)=>keyboard._onKeyDown(event(code,options)),up:code=>keyboard._onKeyUp(event(code))};
}

test('Apple Command release clears missing letter keyups before the modifier',t=>{
  const k=setup(t);k.down('MetaLeft');k.down('KeyC');k.up('MetaLeft');
  assert.deepEqual(k.sent,[[true,'MetaLeft'],[true,'KeyC'],[false,'KeyC'],[false,'MetaLeft']]);
  assert.equal(k.keyboard._down.size,0);
});
test('Apple fresh presses survive omitted keyup but repeats remain suppressed',t=>{
  const k=setup(t);k.down('MetaRight');k.down('KeyC');k.down('KeyC',{repeat:true});k.down('KeyC');k.up('MetaRight');
  assert.deepEqual(k.sent,[[true,'MetaRight'],[true,'KeyC'],[false,'KeyC'],[true,'KeyC'],[false,'KeyC'],[false,'MetaRight']]);
});
test('releasing one of two Commands retains the chord until the last release',t=>{
  const k=setup(t);k.down('MetaLeft');k.down('MetaRight');k.down('ShiftLeft');k.down('KeyZ');k.up('MetaLeft');
  assert.ok(k.keyboard._down.has('KeyZ'));k.up('MetaRight');
  assert.deepEqual(k.sent.slice(-2),[[false,'KeyZ'],[false,'MetaRight']]);
  k.keyboard.releaseAll();assert.equal(k.keyboard._down.size,0);
});
test('focus loss releases letters before modifiers and native repeats stay native',t=>{
  const k=setup(t,false);k.down('MetaLeft');k.down('KeyC');k.down('KeyC');k.keyboard._onBlur();
  assert.deepEqual(k.sent,[[true,'MetaLeft'],[true,'KeyC'],[false,'KeyC'],[false,'MetaLeft']]);
});

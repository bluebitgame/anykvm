import { ProgressiveDecoder } from './remotefx-progressive.js';
import { RemoteFXGL } from './remotefx-gl.js';
import { RemoteFXWebGPU } from './remotefx-webgpu.js';
import { loadEntropy } from './remotefx-entropy.js';

const limit=16*1024*1024;
function reader(bytes){const v=new DataView(bytes.buffer,bytes.byteOffset,bytes.byteLength);return {u16:i=>v.getUint16(i,true),u32:i=>v.getUint32(i,true),rect:i=>[v.getUint16(i,true),v.getUint16(i+2,true),v.getUint16(i+4,true),v.getUint16(i+6,true)]};}
const requireSize=(b,n)=>{if(b.length!==n)throw Error('Invalid RemoteFX command length');};

export class RemoteFXPlayer {
  static async create(draw,onError=()=>{},options={}){
    let canvas=document.createElement('canvas'),gpu;
    try{
      const backend=options.backend||'auto';
      if(!['auto','webgl','webgpu','webgpu-test'].includes(backend))throw Error('Unknown RemoteFX backend');
      if(backend!=='webgl'){
        try{gpu=await RemoteFXWebGPU.create(canvas,{timing:options.timing,allowFallbackAdapter:backend==='webgpu-test'||!!options.allowFallbackAdapter});}
        catch(error){if(backend!=='auto')throw error;canvas=document.createElement('canvas');}
      }
      if(!gpu)gpu=new RemoteFXGL(canvas);
      const decoder=await loadEntropy(options.entropy||'auto');
      let progressive=null;try{progressive=await ProgressiveDecoder.create();}catch{}
      return new RemoteFXPlayer(gpu,decoder.exports,draw,onError,{...options,entropyKind:decoder.kind,progressive});
    }catch(error){gpu?.close();throw error;}
  }
  constructor(gpu,wasm,draw,onError,options={}){this.gpu=gpu;this.progressive=options.progressive||null;this.wasm=wasm;this.entropyKind=options.entropyKind||'scalar';this.draw=draw;this.onError=onError;this.legacy=options.schedule==='legacy';this.profile=!!options.timing;this.gpuTimerAvailable=this.profile&&!!gpu.enableTiming?.();this.queue=[];this.bytes=0;this.scheduled=false;this.rafHandle=null;this.processing=false;this.pendingFrame=null;this.frameTiming=null;this.currentTiming=null;this.generation=0;this.epoch=null;this.inFrame=false;this.closed=false;this.stats=this.emptyStats();gpu.onFatal=error=>this.fail(error);gpu.check?.();gpu.canvas.addEventListener('webglcontextlost',e=>{e.preventDefault();this.fail(Error('WebGL context lost'));});}
  emptyStats(){return {frames:0,displayed:0,superseded:0,decodeMs:0,maxDecodeMs:0};}
  invalidatePresentation(){this.generation++;if(this.rafHandle!==null&&typeof cancelAnimationFrame==='function')cancelAnimationFrame(this.rafHandle);this.rafHandle=null;this.scheduled=false;this.pendingFrame=null;}
  reset(){if(this.closed)return;this.invalidatePresentation();this.queue=[];this.bytes=0;this.epoch=null;this.inFrame=false;this.frameTiming=null;this.currentTiming=null;this.gpu.reset(640,480);this.progressive?.reset();}
  close(){if(this.closed)return;this.closed=true;this.invalidatePresentation();this.queue=[];this.bytes=0;this.frameTiming=null;this.currentTiming=null;this.gpu.close();this.progressive?.reset();}
  fail(error){if(this.closed)return;this.close();this.onError(error);}
  push(bytes){if(this.closed)return;if(bytes.length<16||bytes.length>limit||this.bytes+bytes.length>limit||this.queue.length>=128){this.fail(Error('RemoteFX queue or message limit'));return;}this.queue.push({bytes,receivedAt:this.profile?performance.now():0});this.bytes+=bytes.length;if(this.legacy)this.scheduleLegacy();else this.drain();}
  drain(){if(this.processing||this.closed)return;this.processing=true;try{while(this.queue.length&&!this.closed){const p=this.queue.shift();this.bytes-=p.bytes.length;this.consume(p.bytes,p.receivedAt);}}catch(error){this.fail(error);}finally{this.processing=false;}}
  scheduleLegacy(){if(this.scheduled||this.closed)return;this.scheduled=true;const generation=this.generation;this.rafHandle=requestAnimationFrame(()=>{if(this.closed||generation!==this.generation)return;this.scheduled=false;this.rafHandle=null;const p=this.queue.shift();if(!p)return;this.bytes-=p.bytes.length;try{this.consume(p.bytes,p.receivedAt);}catch(e){this.fail(e);return;}if(this.queue.length)this.scheduleLegacy();});}
  schedulePresentation(){if(this.scheduled||this.closed||!this.pendingFrame)return;this.scheduled=true;const generation=this.generation;this.rafHandle=requestAnimationFrame(()=>{if(this.closed||generation!==this.generation)return;this.scheduled=false;this.rafHandle=null;this.presentPending();});}
  presentPending(){if(this.closed||!this.pendingFrame)return;const frame=this.pendingFrame;this.pendingFrame=null;try{const start=frame.timing?performance.now():0;if(frame.timing)frame.timing.presentationWaitMs=start-frame.readyAt;this.gpu.presentStaged(frame.timing);if(frame.timing)frame.timing.presentationSubmitMs=performance.now()-start;this.stats.displayed++;this.draw(this.gpu.canvas,frame);}catch(error){this.fail(error);}}
  newTiming(receivedAt,started,stamp=0){if(!this.profile)return null;const t={receivedAt,startedAt:started,inputQueueMs:started-receivedAt,processingMs:0,inputCopyMs:0,entropyMs:0,coefficientPackMs:0,coefficientUploadMs:0,coefficientNarrowTiles:0,coefficientWideTiles:0,reconstructionSubmitMs:0,reconstructionBatches:0,reconstructedTiles:0,snapshotSubmitMs:0,flushSubmitMs:0,gpuTimerAvailable:this.gpuTimerAvailable,gpuQueries:0,gpuResolved:0};if(Number.isSafeInteger(stamp)&&stamp>0){t.serverEnqueueWallMs=stamp/1000;t.serverQueueToHandlerMs=performance.timeOrigin+receivedAt-t.serverEnqueueWallMs;t.wallClockOffsetMs=Date.now()-(performance.timeOrigin+performance.now());}return t;}
  completeFrame(frameID,stamp,timing,decodeMs){
    const info={frameID,serverTimestamp:stamp,decodeMs,timing};this.stats.frames++;this.stats.decodeMs+=decodeMs;this.stats.maxDecodeMs=Math.max(this.stats.maxDecodeMs,decodeMs);
    if(this.legacy){const start=timing?performance.now():0;this.gpu.present(timing);if(timing){timing.presentationWaitMs=0;timing.presentationSubmitMs=performance.now()-start;timing.parseAndOtherMs=Math.max(0,timing.processingMs-timing.inputCopyMs-timing.entropyMs-timing.coefficientPackMs-timing.coefficientUploadMs-timing.reconstructionSubmitMs);}this.stats.displayed++;this.draw(this.gpu.canvas,info);return;}
    let start=timing?performance.now():0;this.gpu.stagePresentation(timing);if(timing){timing.snapshotSubmitMs+=performance.now()-start;start=performance.now();}this.gpu.submit();if(timing){timing.flushSubmitMs+=performance.now()-start;timing.parseAndOtherMs=Math.max(0,timing.processingMs-timing.inputCopyMs-timing.entropyMs-timing.coefficientPackMs-timing.coefficientUploadMs-timing.reconstructionSubmitMs);}
    info.readyAt=timing?performance.now():0;if(this.pendingFrame)this.stats.superseded++;this.pendingFrame=info;this.schedulePresentation();
  }
  consume(bytes,receivedAt=performance.now()){
    const v=new DataView(bytes.buffer,bytes.byteOffset,bytes.byteLength),epoch=v.getBigUint64(0,true);
    if(epoch!==this.epoch){this.invalidatePresentation();this.gpu.reset(640,480);this.progressive?.reset();this.inFrame=false;this.frameTiming=null;this.epoch=epoch;}
    const stamp=Number(v.getBigUint64(8,true)),started=performance.now();let segment=started,timing=this.frameTiming||this.newTiming(receivedAt,started,stamp);this.currentTiming=timing;
    for(let offset=16;offset<bytes.length;){
      if(bytes.length-offset<8)throw Error('Truncated RemoteFX command');const kind=v.getUint16(offset,true),n=v.getUint32(offset+4,true);
      if(n<8||n>bytes.length-offset)throw Error('Invalid RemoteFX command size');
      const b=bytes.subarray(offset+8,offset+n);offset+=n;const r=reader(b),g=this.gpu;
      switch(kind){
        case 0x13:break;
        case 0xe:requireSize(b,332);g.size(r.u32(0),r.u32(4));g.mapping=null;break;
        case 9:requireSize(b,7);if(b[6]!==0x20&&b[6]!==0x21)throw Error('Unsupported RemoteFX pixel format');g.create(r.u16(0),r.u16(2),r.u16(4));break;
        case 0xa:requireSize(b,2);g.remove(r.u16(0));this.progressive?.remove(r.u16(0));break;
        case 0xf:{requireSize(b,12);const s=g.surface(r.u16(0)),x=r.u32(4),y=r.u32(8);if(x+s.w>g.width||y+s.h>g.height)throw Error('Invalid RemoteFX mapping');g.mapping={id:r.u16(0),x,y,w:s.w,h:s.h};break;}
        case 0x17:{requireSize(b,20);g.surface(r.u16(0));const x=r.u32(4),y=r.u32(8),w=r.u32(12),h=r.u32(16);if(!w||!h||x+w>g.width||y+h>g.height)throw Error('Invalid RemoteFX scaled mapping');g.mapping={id:r.u16(0),x,y,w,h};break;}
        case 0xb:requireSize(b,8);if(this.inFrame)throw Error('Nested RemoteFX frame');if(!timing){timing=this.newTiming(receivedAt,performance.now(),stamp);this.currentTiming=timing;}this.frameTiming=timing;this.frameID=r.u32(4);this.inFrame=true;break;
        case 0xc:{requireSize(b,4);if(!this.inFrame||r.u32(0)!==this.frameID)throw Error('Invalid RemoteFX frame end');this.inFrame=false;const now=performance.now();if(timing)timing.processingMs+=now-segment;this.completeFrame(this.frameID,stamp,timing,now-started);this.frameTiming=null;timing=null;this.currentTiming=null;segment=performance.now();break;}
        case 2:if(!this.inFrame||!this.progressive)throw Error('Progressive decoder unavailable');this.progressive.update(b,g,this.currentTiming);break;
        case 1:if(!this.inFrame)throw Error('RemoteFX update outside frame');this.bitmap(b);break;
        case 4:{if(!this.inFrame||b.length<8)throw Error('Invalid RemoteFX fill');requireSize(b,8+r.u16(6)*8);const rects=[];for(let i=8;i<b.length;i+=8)rects.push(r.rect(i));g.fill(r.u16(0),b.subarray(2,5),rects);break;}
        case 5:{if(!this.inFrame||b.length<14)throw Error('Invalid RemoteFX copy');requireSize(b,14+r.u16(12)*4);const points=[];for(let i=14;i<b.length;i+=4)points.push([r.u16(i),r.u16(i+2)]);g.copy(r.u16(0),r.u16(2),r.rect(4),points);break;}
        case 6:requireSize(b,20);if(!this.inFrame)throw Error('RemoteFX cache outside frame');g.cachePut(r.u16(10),r.u16(0),r.rect(12));break;
        case 7:{if(!this.inFrame||b.length<6)throw Error('Invalid RemoteFX cache copy');requireSize(b,6+r.u16(4)*4);const points=[];for(let i=6;i<b.length;i+=4)points.push([r.u16(i),r.u16(i+2)]);g.cacheCopy(r.u16(0),r.u16(2),points);break;}
        case 8:requireSize(b,2);g.evict(r.u16(0));break;
        case 3:requireSize(b,6);this.progressive?.deleteContext(r.u16(0),r.u32(2));break;
        case 0x11:requireSize(b,2);if(r.u16(0))throw Error('Unexpected RemoteFX cache import');break;
        default:throw Error(`Unsupported browser RDP command ${kind}`);
      }
    }
    if(timing&&this.inFrame){timing.processingMs+=performance.now()-segment;this.frameTiming=timing;}this.currentTiming=null;
  }
  bitmap(b){
    if(b.length<17)throw Error('Short RemoteFX bitmap');const r=reader(b),id=r.u16(0),s=this.gpu.surface(id),dest=this.gpu.rect(s,r.rect(5)),codec=r.u16(2);
    if(r.u32(13)!==b.length-17||(b[4]!==0x20&&b[4]!==0x21))throw Error('Invalid RemoteFX bitmap');
    if(codec===0){if((dest[2]-dest[0])*(dest[3]-dest[1])*4!==b.length-17)throw Error('Invalid raw bitmap size');this.gpu.raw(id,dest,b.subarray(17));return;}
    if(codec!==3)throw Error('Unsupported browser bitmap codec');let regions=[dest];
    for(let offset=17;offset<b.length;){
      if(b.length-offset<6)throw Error('Short RemoteFX block');const size=r.u32(offset+2),kind=r.u16(offset);if(size<6||size>b.length-offset)throw Error('Invalid RemoteFX block size');const block=b.subarray(offset,offset+size),q=reader(block);offset+=size;
      if(kind===0xccc6){if(size<15)throw Error('Short RemoteFX region');const count=q.u16(9);if(size!==15+count*8)throw Error('Invalid RemoteFX regions');regions=count?[]:[dest];for(let i=0;i<count;i++){const p=11+i*8,x=dest[0]+q.u16(p),y=dest[1]+q.u16(p+2);regions.push([x,y,x+q.u16(p+4),y+q.u16(p+6)]);}}
      if(kind===0xccc7){if(size<22||q.u16(8)!==0xcac2||block[15]!==64)throw Error('Invalid RemoteFX tileset');const mode=(q.u16(12)>>10)&15;if(mode!==1&&mode!==4)throw Error('Unsupported RemoteFX entropy mode');let p=22+block[14]*5;if(p>size||q.u32(18)!==size-p)throw Error('Invalid RemoteFX quantization tables');const tables=block.subarray(22,p),count=q.u16(16);let slots=0,instances=[];
        const flush=()=>{if(slots){const start=this.currentTiming?performance.now():0;this.gpu.batch(slots,id,instances,this.currentTiming);if(this.currentTiming){this.currentTiming.reconstructionSubmitMs+=performance.now()-start;this.currentTiming.reconstructionBatches++;this.currentTiming.reconstructedTiles+=slots;}}slots=0;instances=[];};
        for(let i=0;i<count;i++){
          if(size-p<19||q.u16(p)!==0xcac3)throw Error('Invalid RemoteFX tile');const n=q.u32(p+2);if(n<19||n>size-p||n+tables.length>200000)throw Error('Invalid RemoteFX tile size');let stageStart=this.currentTiming?performance.now():0;const tile=block.subarray(p,p+n),input=new Uint8Array(this.wasm.memory.buffer,this.wasm.fx_input(),n+tables.length);input.set(tile);input.set(tables,n);
          if(this.currentTiming){this.currentTiming.inputCopyMs+=performance.now()-stageStart;stageStart=performance.now();}if(!this.wasm.fx_tile(n,tables.length,mode))throw Error('RemoteFX entropy decode failed');if(this.currentTiming){this.currentTiming.entropyMs+=performance.now()-stageStart;stageStart=performance.now();}
          this.gpu.upload(slots,new Int16Array(this.wasm.memory.buffer,this.wasm.fx_output(),4096*4),new Int32Array(this.wasm.memory.buffer,this.wasm.fx_shifts(),40));
          if(this.currentTiming){this.currentTiming.coefficientUploadMs+=performance.now()-stageStart;this.currentTiming.entropyCalls=(this.currentTiming.entropyCalls||0)+1;}
          const x=dest[0]+64*q.u16(p+9),y=dest[1]+64*q.u16(p+11);
          for(const region of regions){const left=Math.max(x,dest[0],region[0]),top=Math.max(y,dest[1],region[1]),right=Math.min(x+64,dest[2],region[2]),bottom=Math.min(y+64,dest[3],region[3]);if(right>left&&bottom>top)instances.push(left,top,right,bottom,left-x,top-y,slots);if(instances.length>16384*7)throw Error('RemoteFX draw limit');}
          slots++;p+=n;if(slots===64)flush();
        }
        flush();if(p!==size)throw Error('Trailing RemoteFX tile bytes');
      }
    }
  }
  takeDiagnostics(){const s=this.stats;this.stats=this.emptyStats();return {output:s.displayed,decoded:s.frames,superseded:s.superseded,decodeAvgMs:s.frames?s.decodeMs/s.frames:0,decodeMaxMs:s.maxDecodeMs,queue:this.queue.length,entropy:this.entropyKind};}
}

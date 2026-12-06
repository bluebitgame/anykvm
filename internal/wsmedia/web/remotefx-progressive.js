const stateLimit=128*1024*1024;
const read=b=>new DataView(b.buffer,b.byteOffset,b.byteLength);

export class ProgressiveDecoder {
  static async create(){
    const response=await fetch(new URL('./progressive.wasm',import.meta.url));if(!response.ok)throw Error('Progressive WASM unavailable');
    const bytes=await response.arrayBuffer();if(bytes.byteLength>128*1024||!WebAssembly.validate(bytes))throw Error('Invalid Progressive WASM');
    const {instance}=await WebAssembly.instantiate(bytes,{}),e=instance.exports;
    for(const name of ['memory','pg_input','pg_output','pg_alloc','pg_zero','pg_reset','pg_decode_tile','pg_pack_ref'])if(!e[name])throw Error('Invalid Progressive WASM ABI');
    return new ProgressiveDecoder(e);
  }
  constructor(wasm){this.wasm=wasm;this.reset();}
  reset(){this.wasm.pg_reset();this.diff=false;this.surfaces=new Map();this.free=[[],[]];this.bytes=0;}
  alloc(kind){const size=kind?12328:49160;if(this.bytes+size>stateLimit)throw Error('Progressive state limit');const old=this.free[kind].pop(),p=old||this.wasm.pg_alloc(kind);if(!p||old&&!this.wasm.pg_zero(p,kind))throw Error('Progressive WASM memory limit');this.bytes+=size;return p;}
  release(p,kind){this.free[kind].push(p);this.bytes-=kind?12328:49160;}
  surface(id){let s=this.surfaces.get(id);if(!s){s={refs:new Map(),contexts:new Map()};this.surfaces.set(id,s);}return s;}
  deleteContext(id,context){this.surfaces.get(id)?.contexts.delete(context);}
  remove(id){const s=this.surfaces.get(id);if(!s)return;for(const r of s.refs.values()){this.release(r.p,0);if(r.history)this.release(r.history,1);}this.surfaces.delete(id);}
  update(bytes,gpu,timing=null){
    if(bytes.length<13)throw Error('Short Progressive bitmap');const v=read(bytes),u16=i=>v.getUint16(i,true),u32=i=>v.getUint32(i,true),id=u16(0),surface=gpu.surface(id);
    if(u16(2)!==9||(bytes[8]!==0x20&&bytes[8]!==0x21)||u32(9)!==bytes.length-13)throw Error('Invalid Progressive bitmap');
    const s=this.surface(id),context=u32(4);let c=s.contexts.get(context);if(!c){if(s.contexts.size>=64)throw Error('Progressive context limit');c={frame:false};s.contexts.set(context,c);}
    // Keep uploaded snapshots in wire order across REGIONs in this command.
    // Flush before returning, changing layout or reusing the bounded atlas.
    // Only the current command is grouped; per-tile entropy remains immediate.
    const tileLimit=64;
    let slots=0,instances=[],mode=0,packed16=false;
    // A wide reference keeps the rest of this command wide, bounding format
    // switches even when narrow and wide tiles alternate.
    let allowPacked16=!!(gpu.progressivePacked16&&this.wasm.pg_pack_ref16);
    const flush=()=>{if(slots){const t=timing?performance.now():0;gpu.batchProgressive(slots,id,instances,mode,timing,packed16);if(timing){timing.reconstructionSubmitMs+=performance.now()-t;timing.reconstructionBatches=(timing.reconstructionBatches||0)+1;timing.reconstructedTiles=(timing.reconstructedTiles||0)+slots;}}slots=0;instances=[];};
    for(let offset=13;offset<bytes.length;){
      if(bytes.length-offset<6)throw Error('Short Progressive block');const n=u32(offset+2),kind=u16(offset);if(n<6||n>bytes.length-offset)throw Error('Invalid Progressive block');const b=bytes.subarray(offset,offset+n),q=read(b),q16=i=>q.getUint16(i,true),q32=i=>q.getUint32(i,true);offset+=n;
      switch(kind){
        case 0xccc0:if(n!==12||q32(6)!==0xcaccacca||q16(10)!==0x100)throw Error('Invalid Progressive sync');break;
        case 0xccc1:if(n!==12)throw Error('Invalid Progressive frame');c.frame=true;break;
        case 0xccc2:if(n!==6)throw Error('Invalid Progressive frame end');c.frame=false;break;
        case 0xccc3:if(n!==10||q16(7)!==64)throw Error('Invalid Progressive context');this.diff=!!(b[9]&1);break;
        case 0xccc4:{
          if(!c.frame)break;if(n<18||b[6]!==64)throw Error('Invalid Progressive region');const rects=q16(7),baseCount=b[9],progCount=b[10],count=q16(12),start=18+rects*8,end=start+baseCount*5+progCount*16,reduced=b[11]&1;
          if(!rects||baseCount>7||end>n||q32(14)!==n-end)throw Error('Invalid Progressive tables');let p=end;
          for(let i=0;i<count;i++){
            if(n-p<14)throw Error('Short Progressive tile');const size=q32(p+2);if(size<14||size>n-p||size+end-start>524288)throw Error('Invalid Progressive tile size');
            const x=q16(p+9),y=q16(p+11),key=y*65536+x;if(x*64>=surface.w||y*64>=surface.h)throw Error('Progressive tile outside surface');
            // A tile's sign/precision history is shared across codec contexts.
            let ref=s.refs.get(key);if(!ref){ref={p:this.alloc(0),reduced};s.refs.set(key,ref);}const history=ref.history||(ref.history=this.alloc(1));
            let time=timing?performance.now():0;const input=new Uint8Array(this.wasm.memory.buffer,this.wasm.pg_input(),size+end-start);input.set(b.subarray(p,p+size));input.set(b.subarray(start,end),size);
            if(timing){timing.inputCopyMs+=performance.now()-time;time=performance.now();}
            if(!this.wasm.pg_decode_tile(ref.p,history,size,baseCount,progCount,reduced,this.diff?1:0))throw Error('Progressive tile entropy/state decode failed');ref.reduced=reduced;
            if(timing){timing.entropyMs+=performance.now()-time;timing.entropyCalls=(timing.entropyCalls||0)+1;}p+=size;
          }
          if(p!==n)throw Error('Trailing Progressive tile bytes');
          // All compressed tiles are applied before clipping. A region can
          // reuse tiles decoded by an earlier region without repeating them.
          const draws=new Map();let clippingWork=0;
          for(let i=0;i<rects;i++){const p=18+i*8,x=q16(p),y=q16(p+2),w=q16(p+4),h=q16(p+6);if(!w||!h||x+w>surface.w||y+h>surface.h)throw Error('Progressive rectangle outside surface');
            for(let ty=Math.floor(y/64);ty<=Math.floor((y+h-1)/64);ty++)for(let tx=Math.floor(x/64);tx<=Math.floor((x+w-1)/64);tx++){if(++clippingWork>16384)throw Error('Progressive clipping work limit');const key=ty*65536+tx,ref=s.refs.get(key);if(!ref)throw Error('Progressive region has no tile reference');let d=draws.get(key);if(!d){d={ref,x:tx*64,y:ty*64,rects:[]};draws.set(key,d);}d.rects.push([Math.max(x,d.x),Math.max(y,d.y),Math.min(x+w,d.x+64),Math.min(y+h,d.y+64)]);}
          }
          for(const d of draws.values()){
            if(slots&&(mode!==d.ref.reduced||instances.length+d.rects.length*7>16384*7))flush();mode=d.ref.reduced;let time=timing?performance.now():0;
            const narrow=allowPacked16&&!!this.wasm.pg_pack_ref16(d.ref.p);if(!narrow)allowPacked16=false;
            if(!narrow&&!this.wasm.pg_pack_ref(d.ref.p))throw Error('Progressive reference unavailable');
            if(timing){timing.coefficientPackMs=(timing.coefficientPackMs||0)+performance.now()-time;const key=narrow?'coefficientNarrowTiles':'coefficientWideTiles';timing[key]=(timing[key]||0)+1;}
            if(slots&&packed16!==narrow)flush();packed16=narrow;time=timing?performance.now():0;
            gpu.uploadProgressive(slots,new (narrow?Int16Array:Int32Array)(this.wasm.memory.buffer,this.wasm.pg_output(),4096*4),narrow);if(timing)timing.coefficientUploadMs+=performance.now()-time;
            for(const r of d.rects){instances.push(...r,r[0]-d.x,r[1]-d.y,slots);if(instances.length>16384*7)throw Error('Progressive draw limit');}
            if(++slots===tileLimit)flush();
          }break;
        }
        default:throw Error('Unsupported Progressive block');
      }
    }
    flush();
  }
}

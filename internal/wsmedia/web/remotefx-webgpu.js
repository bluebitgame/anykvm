import { progressiveReconstructionShader } from './remotefx-progressive-gpu.js';

// One workgroup per tile. Integer lifting stays in 16 KiB of shared memory;
// only packed coefficients enter global memory and final RGBA leaves it.
function lift(n, vertical) {
  const a=n*n,b=4096-4*a,count=4*a/256,name=`${vertical?'v':'h'}${n}`;
  const indices=vertical
    ? `let low=${b}+k*${2*n}+row;let high=${b+2*a}+k*${2*n}+row;let prev=${b+2*a}+max(0,k-1)*${2*n}+row;`
    : `let low=${b}+select(1,3,row<${n})*${a}+(row%${n})*${n}+k;let high=${b}+select(2,0,row<${n})*${a}+(row%${n})*${n}+k;let prev=high+max(0,k-1)-k;`;
  const high=vertical?`${b+2*a}+k*${2*n}+row`:`${b}+select(2,0,row<${n})*${a}+(row%${n})*${n}+k`;
  return `fn e_${name}(k:i32,row:i32)->i32{${indices}return narrow(tile[low]-((tile[high]+tile[prev]+1)>>1u));}
fn ${name}(lane:u32){var values:array<i32,${count}>;
for(var j=0u;j<${count}u;j++){let i=${b}u+lane+256u*j;let p=i32(i)-${b};let x=p%${2*n};let y=p/${2*n};
let k=${vertical?'y':'x'}/2;let row=${vertical?'x':'y'};var v=e_${name}(k,row);
if((${vertical?'y':'x'}&1)!=0){v=narrow(2*tile[${high}]+((v+e_${name}(min(${n-1},k+1),row))>>1u));}values[j]=v;}
workgroupBarrier();for(var j=0u;j<${count}u;j++){tile[${b}u+lane+256u*j]=values[j];}workgroupBarrier();}`;
}

export function reconstructionShader() {
  const stages=[8,16,32].flatMap(n=>[lift(n,false),lift(n,true)]).join('\n');
  const components=[0,1,2].map(c=>`{
for(var j=0u;j<16u;j++){let i=lane+256u*j;let word=coefficients[group.x*8192u+i*2u+${c>>1}u];
let v=bitcast<i32>((word>>${c%2*16}u)&65535u);let signed=v-select(0,65536,v>=32768);
tile[i]=narrow(bitcast<i32>(bitcast<u32>(signed)<<u32(shifts[group.x*40u+band(i)*4u+${c}u])));}
workgroupBarrier();h8(lane);v8(lane);h16(lane);v16(lane);h32(lane);v32(lane);
for(var j=0u;j<16u;j++){colors[j][${c}]=tile[lane+256u*j];}workgroupBarrier();}`).join('\n');
  return `@group(0) @binding(0) var<storage,read> coefficients:array<u32>;
@group(0) @binding(1) var<storage,read> shifts:array<i32>;
@group(0) @binding(2) var output:texture_storage_2d<rgba8unorm,write>;
var<workgroup> tile:array<i32,4096>;
fn narrow(v:i32)->i32{let w=bitcast<u32>(v)&65535u;return i32(w)-select(0,65536,w>=32768u);}
fn band(i:u32)->u32{if(i<1024u){return 0u;}if(i<2048u){return 1u;}if(i<3072u){return 2u;}if(i<3328u){return 3u;}if(i<3584u){return 4u;}if(i<3840u){return 5u;}if(i<3904u){return 6u;}if(i<3968u){return 7u;}if(i<4032u){return 8u;}return 9u;}
${stages}
@compute @workgroup_size(256) fn main(@builtin(local_invocation_index) lane:u32,@builtin(workgroup_id) group:vec3<u32>){
var colors:array<vec3<i32>,16>;${components}
for(var j=0u;j<16u;j++){let i=lane+256u*j;let v=colors[j];let t=vec3<i32>(v.x+4096+2*v.y,v.x+4096-v.z,v.x+4096+v.z);
let r=vec3<i32>(-14942*v.y,-22554*v.y+18734*v.z,26345*v.z);
let bgr=clamp((t>>vec3<u32>(5u))+((((t&vec3<i32>(31))<<vec3<u32>(16u))+r)>>vec3<u32>(21u)),vec3<i32>(0),vec3<i32>(255));
let p=vec2<i32>(i32(group.x%16u)*64+i32(i%64u),i32(group.x/16u)*64+i32(i/64u));textureStore(output,p,vec4<f32>(vec3<f32>(bgr.zyx)/255.,1.));}}
`;
}

const FULLSCREEN=`struct Vertex{@builtin(position) position:vec4<f32>,@location(0) uv:vec2<f32>};
@vertex fn vertex(@builtin(vertex_index) i:u32)->Vertex{let p=vec2<f32>(f32((i<<1u)&2u),f32(i&2u));return Vertex(vec4<f32>(p*vec2<f32>(2.,-2.)+vec2<f32>(-1.,1.),0.,1.),p);}`;
const BLIT=FULLSCREEN+`@group(0) @binding(0) var source:texture_2d<f32>;
@fragment fn fragment(v:Vertex)->@location(0) vec4<f32>{let size=vec2<i32>(textureDimensions(source));return textureLoad(source,clamp(vec2<i32>(v.uv*vec2<f32>(size)),vec2<i32>(0),size-1),0);}`;
const FILL=FULLSCREEN+`@group(0) @binding(0) var<uniform> color:vec4<f32>;
@fragment fn fragment()->@location(0) vec4<f32>{return color;}`;
const TILES=`struct Vertex{@builtin(position) position:vec4<f32>,@location(0) coord:vec2<f32>,@location(1) @interpolate(flat) tile:u32};
@group(0) @binding(0) var<uniform> size:vec2<f32>;
@group(0) @binding(1) var source:texture_2d<f32>;
@vertex fn vertex(@builtin(vertex_index) i:u32,@location(0) box:vec4<f32>,@location(1) origin:vec3<f32>)->Vertex{
let p=vec2<f32>(f32(i&1u),f32(i>>1u));let q=mix(box.xy,box.zw,p);return Vertex(vec4<f32>(q/size*vec2<f32>(2.,-2.)+vec2<f32>(-1.,1.),0.,1.),origin.xy+p*(box.zw-box.xy),u32(origin.z));}
@fragment fn fragment(v:Vertex)->@location(0) vec4<f32>{let p=vec2<i32>(v.coord)+vec2<i32>(i32(v.tile%16u)*64,i32(v.tile/16u)*64);return textureLoad(source,p,0);}`;

export class RemoteFXWebGPU {
  static async create(canvas, options={}) {
    if(!globalThis.navigator?.gpu)throw Error('WebGPU unavailable');
    const adapter=await navigator.gpu.requestAdapter({powerPreference:'high-performance'});
    if(!adapter)throw Error('WebGPU adapter unavailable');
    const fallback=adapter.info?.isFallbackAdapter??adapter.isFallbackAdapter;
    if(fallback!==false&&!options.allowFallbackAdapter)throw Error('Hardware WebGPU adapter unavailable');
    if(adapter.limits.maxComputeWorkgroupStorageSize<16384||adapter.limits.maxComputeInvocationsPerWorkgroup<256)throw Error('WebGPU compute limits unsupported');
    const features=options.timing&&adapter.features.has('timestamp-query')?['timestamp-query']:[];
    const device=await adapter.requestDevice({requiredFeatures:features});let gpu;
    try{gpu=new RemoteFXWebGPU(canvas,device,adapter.info,features.length>0);await gpu.initialize();return gpu;}
    catch(error){if(gpu)gpu.close();else device.destroy();throw error;}
  }
  constructor(canvas,device,info,timestamps=false){
    this.kind='webgpu';this.canvas=canvas;this.device=device;this.adapterInfo=info;this.timestamps=timestamps;this.closed=false;this.error=null;this.onFatal=null;
    this.maxSize=device.limits.maxTextureDimension2D;this.surfaces=new Map();this.cache=new Map();this.pixels=0;this.presentation=null;this.encoder=null;this.temporary=[];this.flights=new Set();this.pendingBytes=0;this.readbacks=0;this.pendingTimers=new Set();this.timerReads=[];
    this.coefficients=new Int16Array(64*4096*4);this.shifts=new Int32Array(64*40);
    this.context=canvas.getContext('webgpu');if(!this.context)throw Error('WebGPU canvas unavailable');
    this.format=navigator.gpu.getPreferredCanvasFormat();this.configure();
    device.lost.then(info=>{if(!this.closed)this.fatal(Error(`WebGPU device lost: ${info.message||info.reason}`));});
    device.addEventListener('uncapturederror',e=>{e.preventDefault();this.fatal(e.error);});
  }
  async initialize(){
    const d=this.device;d.pushErrorScope('validation');
    const compute=d.createShaderModule({code:reconstructionShader()});
    this.reconstruct=await d.createComputePipelineAsync({layout:'auto',compute:{module:compute,entryPoint:'main'}});
    const render=async(code,format,extra={})=>{const module=d.createShaderModule({code});return d.createRenderPipelineAsync({layout:'auto',vertex:{module,entryPoint:'vertex',...(extra.vertex||{})},fragment:{module,entryPoint:'fragment',targets:[{format}]},primitive:{topology:extra.topology||'triangle-list'}});};
    this.blitPipeline=await render(BLIT,'rgba8unorm');this.presentPipeline=this.format==='rgba8unorm'?this.blitPipeline:await render(BLIT,this.format);
    this.fillPipeline=await render(FILL,'rgba8unorm');
    this.tilePipeline=await render(TILES,'rgba8unorm',{topology:'triangle-strip',vertex:{buffers:[{arrayStride:28,stepMode:'instance',attributes:[{shaderLocation:0,offset:0,format:'float32x4'},{shaderLocation:1,offset:16,format:'float32x3'}]}]}});
    const error=await d.popErrorScope();if(error)throw Error(error.message);
    this.coefficientBuffer=d.createBuffer({size:this.coefficients.byteLength,usage:GPUBufferUsage.STORAGE|GPUBufferUsage.COPY_DST});
    this.shiftBuffer=d.createBuffer({size:this.shifts.byteLength,usage:GPUBufferUsage.STORAGE|GPUBufferUsage.COPY_DST});
    this.atlas=this.texture(1024,256,true);
    this.computeBind=d.createBindGroup({layout:this.reconstruct.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:this.coefficientBuffer}},{binding:1,resource:{buffer:this.shiftBuffer}},{binding:2,resource:this.atlas.view}]});
    this.progressiveCoefficients=new Int32Array(64*4096*4);
    this.progressiveBuffer=d.createBuffer({size:this.progressiveCoefficients.byteLength,usage:GPUBufferUsage.STORAGE|GPUBufferUsage.COPY_DST});
    this.progressivePipelines=[];this.progressiveBinds=[];
    d.pushErrorScope('validation');
    for(const reduced of [0,1]){const module=d.createShaderModule({code:progressiveReconstructionShader(reduced)}),pipeline=await d.createComputePipelineAsync({layout:'auto',compute:{module,entryPoint:'main'}});this.progressivePipelines.push(pipeline);this.progressiveBinds.push(d.createBindGroup({layout:pipeline.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:this.progressiveBuffer}},{binding:1,resource:this.atlas.view}]}));}
    const progressiveError=await d.popErrorScope();if(progressiveError)throw Error(progressiveError.message);
    this.reset(640,480);
  }
  fatal(error){if(this.closed||this.error)return;this.error=error instanceof Error?error:Error(String(error?.message||error));this.onFatal?.(this.error);}
  check(){if(this.closed)throw Error('WebGPU backend closed');if(this.error)throw this.error;}
  configure(){this.context.configure({device:this.device,format:this.format,alphaMode:'opaque',usage:GPUTextureUsage.RENDER_ATTACHMENT|GPUTextureUsage.COPY_SRC});}
  commands(){this.check();return this.encoder||(this.encoder=this.device.createCommandEncoder());}
  texture(w,h,storage=false){if(!Number.isInteger(w)||!Number.isInteger(h)||w<1||h<1||w>this.maxSize||h>this.maxSize)throw Error('RemoteFX texture dimensions unsupported');const texture=this.device.createTexture({size:[w,h],format:'rgba8unorm',usage:GPUTextureUsage.COPY_SRC|GPUTextureUsage.COPY_DST|GPUTextureUsage.TEXTURE_BINDING|GPUTextureUsage.RENDER_ATTACHMENT|(storage?GPUTextureUsage.STORAGE_BINDING:0)});return {texture,view:texture.createView(),w,h};}
  destroyTexture(t){t?.texture.destroy();}
  buffer(data,usage){if(this.pendingBytes+data.byteLength>16777216||this.temporary.length>=1024)throw Error('WebGPU transient resource limit');const b=this.device.createBuffer({size:Math.max(16,(data.byteLength+3)&~3),usage,mappedAtCreation:true});new Uint8Array(b.getMappedRange()).set(new Uint8Array(data.buffer,data.byteOffset,data.byteLength));b.unmap();this.temporary.push({buffer:b,bytes:data.byteLength});this.pendingBytes+=data.byteLength;return b;}
  submit(){if(!this.encoder)return;this.check();if(this.flights.size>=64)throw Error('WebGPU submission backlog');const buffers=this.temporary;this.temporary=[];const command=this.encoder.finish();this.encoder=null;this.device.queue.submit([command]);const timers=this.timerReads;this.timerReads=[];for(const q of timers)this.collectTiming(q);const flight={buffers};this.flights.add(flight);this.device.queue.onSubmittedWorkDone().then(()=>this.retire(flight),error=>{this.retire(flight);this.fatal(error);});}
  retire(flight){if(!this.flights.delete(flight))return;for(const b of flight.buffers){b.buffer.destroy();this.pendingBytes-=b.bytes;}}
  reset(w,h){for(const q of this.pendingTimers)q.timing.gpuInvalid=true;if(this.encoder)this.submit();this.destroyTexture(this.presentation);this.presentation=null;for(const t of this.surfaces.values())this.destroyTexture(t);for(const t of this.cache.values())this.destroyTexture(t);this.surfaces.clear();this.cache.clear();this.pixels=0;this.mapping=null;this.size(w,h);}
  size(w,h){if(!Number.isInteger(w)||!Number.isInteger(h)||w<1||h<1||w>this.maxSize||h>this.maxSize||w*h>16777216)throw Error('RemoteFX desktop dimensions unsupported');this.width=w;this.height=h;}
  rect(t,r){if(r.length!==4||r.some(v=>!Number.isInteger(v))||r[0]<0||r[1]<0||r[2]<=r[0]||r[3]<=r[1]||r[2]>t.w||r[3]>t.h)throw Error('RemoteFX rectangle outside surface');return r;}
  surface(id){const s=this.surfaces.get(id);if(!s)throw Error('Unknown RemoteFX surface');return s;}
  create(id,w,h){if(this.surfaces.has(id)||this.surfaces.size>=64||this.pixels+w*h>33554432)throw Error('RemoteFX surface limit');const t=this.texture(w,h);this.pixels+=w*h;this.surfaces.set(id,t);this.clear(t);}
  clear(t){const pass=this.commands().beginRenderPass({colorAttachments:[{view:t.view,loadOp:'clear',storeOp:'store',clearValue:{r:0,g:0,b:0,a:1}}]});pass.end();}
  remove(id){const t=this.surfaces.get(id);if(t){this.submit();this.pixels-=t.w*t.h;this.destroyTexture(t);this.surfaces.delete(id);}if(this.mapping?.id===id)this.mapping=null;}
  fill(id,bgr,rects){const t=this.surface(id);for(const r of rects)this.rect(t,r);const color=this.buffer(new Float32Array([bgr[2]/255,bgr[1]/255,bgr[0]/255,1]),GPUBufferUsage.UNIFORM);const bind=this.device.createBindGroup({layout:this.fillPipeline.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:color}}]});const pass=this.commands().beginRenderPass({colorAttachments:[{view:t.view,loadOp:'load',storeOp:'store'}]});pass.setPipeline(this.fillPipeline);pass.setBindGroup(0,bind);for(const r of rects){pass.setScissorRect(r[0],r[1],r[2]-r[0],r[3]-r[1]);pass.draw(3);}pass.end();}
  snapshot(id,r){const s=this.surface(id);this.rect(s,r);const t=this.texture(r[2]-r[0],r[3]-r[1]);this.copyTexture(s,r,t,[0,0]);return t;}
  copyTexture(from,r,to,p){this.rect(from,r);this.rect(to,[p[0],p[1],p[0]+r[2]-r[0],p[1]+r[3]-r[1]]);this.commands().copyTextureToTexture({texture:from.texture,origin:[r[0],r[1]]},{texture:to.texture,origin:p},[r[2]-r[0],r[3]-r[1]]);}
  deferTexture(t){this.submit();t.texture.destroy();}
  copy(from,to,r,points){const t=this.snapshot(from,r),dst=this.surface(to);try{for(const p of points)this.copyTexture(t,[0,0,t.w,t.h],dst,p);}finally{this.deferTexture(t);}}
  cachePut(slot,id,r){this.evict(slot);const t=this.snapshot(id,r);if(this.pixels+t.w*t.h>33554432){this.deferTexture(t);throw Error('RemoteFX cache limit');}this.cache.set(slot,t);this.pixels+=t.w*t.h;}
  cacheCopy(slot,id,points){const t=this.cache.get(slot);if(!t)throw Error('Unknown RemoteFX cache entry');const dst=this.surface(id);for(const p of points)this.copyTexture(t,[0,0,t.w,t.h],dst,p);}
  evict(slot){const t=this.cache.get(slot);if(t){this.submit();this.pixels-=t.w*t.h;this.destroyTexture(t);this.cache.delete(slot);}}
  raw(id,r,bytes){const s=this.surface(id);this.rect(s,r);this.submit();const w=r[2]-r[0],h=r[3]-r[1],stride=(w*4+255)&~255,rgba=new Uint8Array(stride*h);for(let y=0;y<h;y++)for(let x=0;x<w;x++){const i=(y*w+x)*4,o=y*stride+x*4;rgba[o]=bytes[i+2];rgba[o+1]=bytes[i+1];rgba[o+2]=bytes[i];rgba[o+3]=255;}this.device.queue.writeTexture({texture:s.texture,origin:[r[0],r[1]]},rgba,{bytesPerRow:stride,rowsPerImage:h},[w,h]);}
  upload(slot,packed,shifts){if(slot<0||slot>=64)throw Error('RemoteFX tile batch limit');this.coefficients.set(packed,slot*4096*4);this.shifts.set(shifts,slot*40);}
  uploadProgressive(slot,packed){if(slot<0||slot>=64)throw Error('Progressive tile limit');this.progressiveCoefficients.set(packed,slot*4096*4);}
  batchProgressive(count,id,instances,reduced,timing=null){
    if(count<1||count>64||!this.progressivePipelines[reduced])throw Error('Progressive tile layout');this.submit();this.device.queue.writeBuffer(this.progressiveBuffer,0,this.progressiveCoefficients.buffer,0,count*4096*16);
    const query=this.beginTiming(timing,'gpuReconstructionMs'),pass=this.commands().beginComputePass(query?{timestampWrites:query.writes}:{});pass.setPipeline(this.progressivePipelines[reduced]);pass.setBindGroup(0,this.progressiveBinds[reduced]);pass.dispatchWorkgroups(count);pass.end();this.endTiming(query);
    if(instances.length){const s=this.surface(id),size=this.buffer(new Float32Array([s.w,s.h,0,0]),GPUBufferUsage.UNIFORM),vertex=this.buffer(new Float32Array(instances),GPUBufferUsage.VERTEX),bind=this.device.createBindGroup({layout:this.tilePipeline.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:size}},{binding:1,resource:this.atlas.view}]});const q=this.beginTiming(timing,'gpuTileCopyMs'),render=this.commands().beginRenderPass({colorAttachments:[{view:s.view,loadOp:'load',storeOp:'store'}],...(q?{timestampWrites:q.writes}:{})});render.setPipeline(this.tilePipeline);render.setBindGroup(0,bind);render.setVertexBuffer(0,vertex);render.draw(4,instances.length/7);render.end();this.endTiming(q);}
    this.submit();if(timing)timing.webgpuDispatches=(timing.webgpuDispatches||0)+1;
  }
  batch(count,id,instances,timing=null){
    if(count<1||count>64)throw Error('RemoteFX tile batch limit');this.submit();
    this.device.queue.writeBuffer(this.coefficientBuffer,0,this.coefficients.buffer,0,count*4096*8);this.device.queue.writeBuffer(this.shiftBuffer,0,this.shifts.buffer,0,count*40*4);
    const query=this.beginTiming(timing,'gpuReconstructionMs');const pass=this.commands().beginComputePass(query?{timestampWrites:query.writes}:{});pass.setPipeline(this.reconstruct);pass.setBindGroup(0,this.computeBind);pass.dispatchWorkgroups(count);pass.end();this.endTiming(query);
    if(instances.length){const s=this.surface(id),size=this.buffer(new Float32Array([s.w,s.h,0,0]),GPUBufferUsage.UNIFORM),vertex=this.buffer(new Float32Array(instances),GPUBufferUsage.VERTEX);const bind=this.device.createBindGroup({layout:this.tilePipeline.getBindGroupLayout(0),entries:[{binding:0,resource:{buffer:size}},{binding:1,resource:this.atlas.view}]});const drawQuery=this.beginTiming(timing,'gpuTileCopyMs');const render=this.commands().beginRenderPass({colorAttachments:[{view:s.view,loadOp:'load',storeOp:'store'}],...(drawQuery?{timestampWrites:drawQuery.writes}:{})});render.setPipeline(this.tilePipeline);render.setBindGroup(0,bind);render.setVertexBuffer(0,vertex);render.draw(4,instances.length/7);render.end();this.endTiming(drawQuery);}
    this.submit();if(timing)timing.webgpuDispatches=(timing.webgpuDispatches||0)+1;
  }
  blit(from,to,pipeline,viewport=null,clear=true,timing=null,key=null){const query=this.beginTiming(timing,key);const pass=this.commands().beginRenderPass({colorAttachments:[{view:to.view,loadOp:clear?'clear':'load',storeOp:'store',...(clear?{clearValue:{r:0,g:0,b:0,a:1}}:{})}],...(query?{timestampWrites:query.writes}:{})});pass.setPipeline(pipeline);pass.setBindGroup(0,this.device.createBindGroup({layout:pipeline.getBindGroupLayout(0),entries:[{binding:0,resource:from.view}]}));if(viewport)pass.setViewport(...viewport,0,1);pass.draw(3);pass.end();this.endTiming(query);}
  stagePresentation(timing=null){if(!this.presentation||this.presentation.w!==this.width||this.presentation.h!==this.height){if(this.presentation){this.submit();this.destroyTexture(this.presentation);}this.presentation=this.texture(this.width,this.height);}if(this.mapping){const m=this.mapping;this.blit(this.surface(m.id),this.presentation,this.blitPipeline,[m.x,m.y,m.w,m.h],true,timing,'gpuSnapshotMs');}else this.clear(this.presentation);}
  presentStaged(timing=null){if(!this.presentation)return;this.submit();if(this.canvas.width!==this.presentation.w||this.canvas.height!==this.presentation.h){this.canvas.width=this.presentation.w;this.canvas.height=this.presentation.h;this.configure();}this.lastPresented=this.context.getCurrentTexture();this.blit(this.presentation,{view:this.lastPresented.createView()},this.presentPipeline,null,true,timing,'gpuPresentationMs');this.submit();}
  present(timing=null){this.stagePresentation(timing);this.presentStaged(timing);}
  enableTiming(){return this.timestamps;}
  beginTiming(timing,key){if(!timing||!this.timestamps)return null;if(this.pendingTimers.size>=64){timing.gpuIncomplete=true;return null;}const querySet=this.device.createQuerySet({type:'timestamp',count:2}),resolve=this.device.createBuffer({size:16,usage:GPUBufferUsage.QUERY_RESOLVE|GPUBufferUsage.COPY_SRC}),read=this.device.createBuffer({size:16,usage:GPUBufferUsage.COPY_DST|GPUBufferUsage.MAP_READ});const q={querySet,resolve,read,timing,key,writes:{querySet,beginningOfPassWriteIndex:0,endOfPassWriteIndex:1}};this.pendingTimers.add(q);timing.gpuQueries=(timing.gpuQueries||0)+1;return q;}
  endTiming(q){if(!q)return;const encoder=this.commands();encoder.resolveQuerySet(q.querySet,0,2,q.resolve,0);encoder.copyBufferToBuffer(q.resolve,0,q.read,0,16);this.timerReads.push(q);}
  collectTiming(q){q.read.mapAsync(GPUMapMode.READ).then(()=>{if(this.closed){q.timing.gpuInvalid=true;return;}const times=new BigUint64Array(q.read.getMappedRange());if(times[1]<times[0])q.timing.gpuInvalid=true;else{q.timing[q.key]=(q.timing[q.key]||0)+Number(times[1]-times[0])/1e6;q.timing.gpuResolved=(q.timing.gpuResolved||0)+1;}q.read.unmap();}).catch(()=>{q.timing.gpuInvalid=true;}).finally(()=>{this.pendingTimers.delete(q);q.querySet.destroy();q.resolve.destroy();q.read.destroy();});}
  async readPixels(x=0,y=0,w=this.canvas.width,h=this.canvas.height){
    this.check();if(!this.lastPresented||this.readbacks>=8)throw Error('WebGPU readback unavailable');this.readbacks++;
    const stride=(w*4+255)&~255,buffer=this.device.createBuffer({size:stride*h,usage:GPUBufferUsage.COPY_DST|GPUBufferUsage.MAP_READ});
    try{const encoder=this.device.createCommandEncoder();encoder.copyTextureToBuffer({texture:this.lastPresented,origin:[x,y]},{buffer,bytesPerRow:stride,rowsPerImage:h},[w,h]);this.device.queue.submit([encoder.finish()]);await buffer.mapAsync(GPUMapMode.READ);const data=new Uint8Array(buffer.getMappedRange()),out=new Uint8Array(w*h*4);for(let row=0;row<h;row++)out.set(data.subarray(row*stride,row*stride+w*4),row*w*4);if(this.format==='bgra8unorm')for(let i=0;i<out.length;i+=4){const b=out[i];out[i]=out[i+2];out[i+2]=b;}buffer.unmap();return out;}
    finally{buffer.destroy();this.readbacks--;}
  }
  readMarker(){return this.readPixels(0,0,64,8);}
  close(){if(this.closed)return;this.closed=true;this.encoder=null;for(const q of this.pendingTimers){q.timing.gpuInvalid=true;q.querySet.destroy();q.resolve.destroy();q.read.destroy();}this.pendingTimers.clear();this.timerReads=[];for(const t of [...this.surfaces.values(),...this.cache.values(),this.presentation,this.atlas])this.destroyTexture(t);this.surfaces.clear();this.cache.clear();for(const b of this.temporary)b.buffer.destroy();this.temporary=[];for(const flight of [...this.flights])this.retire(flight);this.coefficientBuffer?.destroy();this.shiftBuffer?.destroy();this.progressiveBuffer?.destroy();this.context?.unconfigure();this.device.destroy();}
}

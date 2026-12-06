import { progressiveLevels, progressiveGLSL, progressiveColorGLSL } from './remotefx-progressive-gpu.js';

// Integer RemoteFX reconstruction. Each pass handles up to 64 tiles with three
// components packed into RGBA16I. Surface/cache textures remain GPU resident.
const VERTEX=`#version 300 es
void main(){vec2 p=vec2((gl_VertexID<<1)&2,gl_VertexID&2);gl_Position=vec4(p*2.-1.,0,1);}`;
const RECONSTRUCT=`
precision highp float;precision highp int;precision highp isampler2D;
uniform isampler2D uInput,uQuant;uniform int uCount;out ivec4 result;
ivec3 narrow(ivec3 v){uvec3 w=uvec3(v)&uvec3(65535u);return ivec3(w)-ivec3(greaterThanEqual(w,uvec3(32768u)))*65536;}
int band(int i){if(i<1024)return 0;if(i<2048)return 1;if(i<3072)return 2;if(i<3328)return 3;if(i<3584)return 4;if(i<3840)return 5;if(i<3904)return 6;if(i<3968)return 7;if(i<4032)return 8;return 9;}
ivec3 readAt(int i,int tile){ivec2 p=ivec2((tile%16)*64+i%64,(tile/16)*64+i/64);ivec3 v=texelFetch(uInput,p,0).rgb;
#if DEQUANT
uvec3 w=(uvec3(v)<<uvec3(texelFetch(uQuant,ivec2(band(i),tile),0).rgb))&uvec3(65535u);v=ivec3(w)-ivec3(greaterThanEqual(w,uvec3(32768u)))*65536;
#endif
return v;}
const int A=N*N,B=4096-4*A;
ivec3 evenAt(int k,int row,int tile){
#if VERTICAL
int low=B+k*(2*N)+row,high=B+2*A+k*(2*N)+row,prev=B+2*A+max(0,k-1)*(2*N)+row;
#else
int low=B+(row<N?3:1)*A+(row%N)*N+k,high=B+(row<N?0:2)*A+(row%N)*N+k,prev=high+(max(0,k-1)-k);
#endif
return narrow(readAt(low,tile)-((readAt(high,tile)+readAt(prev,tile)+1)>>1));}
void main(){ivec2 p=ivec2(gl_FragCoord.xy);int tile=(p.x/64)+(p.y/64)*16,i=(p.y%64)*64+p.x%64;
if(tile>=uCount){result=ivec4(0);return;}if(i<B){result=ivec4(readAt(i,tile),0);return;}
int j=i-B,x=j%(2*N),y=j/(2*N);
#if VERTICAL
int k=y/2,row=x,odd=y&1,high=B+2*A+k*(2*N)+row;
#else
int k=x/2,row=y,odd=x&1,high=B+(row<N?0:2)*A+(row%N)*N+k;
#endif
ivec3 e=evenAt(k,row,tile);if(odd!=0)e=narrow(2*readAt(high,tile)+((e+evenAt(min(N-1,k+1),row,tile))>>1));result=ivec4(e,0);}`;
const TILE_VERTEX=`#version 300 es
precision highp float;layout(location=0)in vec4 box;layout(location=1)in vec3 source;
uniform vec2 uSize;out vec2 coord;flat out int tile;
void main(){vec2 p=vec2(gl_VertexID&1,gl_VertexID>>1);vec2 q=mix(box.xy,box.zw,p);gl_Position=vec4(q/uSize*2.-1.,0,1);coord=source.xy+p*(box.zw-box.xy);tile=int(source.z);}`;
const COLOR=`#version 300 es
precision highp float;precision highp int;precision highp isampler2D;
uniform isampler2D uInput;in vec2 coord;flat in int tile;out vec4 result;
void main(){ivec2 p=ivec2(coord)+ivec2((tile%16)*64,(tile/16)*64);ivec3 v=texelFetch(uInput,p,0).rgb;
// Split at bit 16 to reproduce the native int64 products with bounded int32
// operations for the complete int16 domain, including wavelet overshoot.
ivec3 t=ivec3(v.x+4096+2*v.y,v.x+4096-v.z,v.x+4096+v.z);
ivec3 r=ivec3(-14942*v.y,-22554*v.y+18734*v.z,26345*v.z);
ivec3 bgr=clamp((t>>5)+((((t&31)<<16)+r)>>21),ivec3(0),ivec3(255));result=vec4(vec3(bgr.zyx)/255.,1.);}`;
const DISPLAY=`#version 300 es
precision highp float;precision highp int;uniform sampler2D uInput;uniform vec2 uSize;
out vec4 result;void main(){ivec2 p=ivec2(gl_FragCoord.xy);result=texelFetch(uInput,ivec2(p.x,int(uSize.y)-1-p.y),0);}`;

export class RemoteFXGL {
  constructor(canvas){
    this.canvas=canvas;this.kind='webgl';this.progressivePacked16=true;
    const gl=this.gl=canvas.getContext('webgl2',{alpha:false,antialias:false,depth:false,stencil:false,preserveDrawingBuffer:false});
    if(!gl)throw Error('WebGL 2 unavailable');
    gl.disable(gl.DITHER);gl.disable(gl.BLEND);gl.pixelStorei(gl.UNPACK_ALIGNMENT,1);
    this.maxSize=gl.getParameter(gl.MAX_TEXTURE_SIZE);this.pixels=0;this.surfaces=new Map();this.cache=new Map();this.presentation=null;this.queryExtension=null;this.queries=[];this.queryPoll=null;
    this.vao=gl.createVertexArray();gl.bindVertexArray(this.vao);
    this.atlas=[this.texture(1024,256,gl.RGBA16I),this.texture(1024,256,gl.RGBA16I)];
    this.quant=this.texture(10,64,gl.RGBA32I);this.quantData=new Int32Array(64*40);
    this.passes=[];
    for(const n of [8,16,32])for(const vertical of [0,1])this.passes.push(this.program(VERTEX,`#version 300 es\n#define N ${n}\n#define VERTICAL ${vertical}\n#define DEQUANT ${n===8&&!vertical?1:0}\n`+RECONSTRUCT));
    this.color=this.program(TILE_VERTEX,COLOR);this.displayProgram=this.program(VERTEX,DISPLAY);
    this.tileVAO=gl.createVertexArray();gl.bindVertexArray(this.tileVAO);this.instances=gl.createBuffer();gl.bindBuffer(gl.ARRAY_BUFFER,this.instances);
    gl.enableVertexAttribArray(0);gl.vertexAttribPointer(0,4,gl.FLOAT,false,28,0);gl.vertexAttribDivisor(0,1);
    gl.enableVertexAttribArray(1);gl.vertexAttribPointer(1,3,gl.FLOAT,false,28,16);gl.vertexAttribDivisor(1,1);
    this.reset(640,480);
  }
  program(vs,fs){const gl=this.gl;
    const shader=(type,src)=>{const s=gl.createShader(type);gl.shaderSource(s,src);gl.compileShader(s);if(!gl.getShaderParameter(s,gl.COMPILE_STATUS)){const e=gl.getShaderInfoLog(s);gl.deleteShader(s);throw Error(e);}return s;};
    const v=shader(gl.VERTEX_SHADER,vs),f=shader(gl.FRAGMENT_SHADER,fs),p=gl.createProgram();gl.attachShader(p,v);gl.attachShader(p,f);gl.linkProgram(p);gl.deleteShader(v);gl.deleteShader(f);
    if(!gl.getProgramParameter(p,gl.LINK_STATUS))throw Error(gl.getProgramInfoLog(p));return p;
  }
  texture(w,h,format=this.gl.RGBA8){
    const gl=this.gl;if(!Number.isInteger(w)||!Number.isInteger(h)||w<1||h<1||w>this.maxSize||h>this.maxSize)throw Error('RemoteFX texture dimensions unsupported');
    const texture=gl.createTexture();gl.bindTexture(gl.TEXTURE_2D,texture);gl.texStorage2D(gl.TEXTURE_2D,1,format,w,h);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_MIN_FILTER,gl.NEAREST);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_MAG_FILTER,gl.NEAREST);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_S,gl.CLAMP_TO_EDGE);gl.texParameteri(gl.TEXTURE_2D,gl.TEXTURE_WRAP_T,gl.CLAMP_TO_EDGE);
    const framebuffer=gl.createFramebuffer();gl.bindFramebuffer(gl.FRAMEBUFFER,framebuffer);gl.framebufferTexture2D(gl.FRAMEBUFFER,gl.COLOR_ATTACHMENT0,gl.TEXTURE_2D,texture,0);
    if(format!==gl.RGBA32I&&gl.checkFramebufferStatus(gl.FRAMEBUFFER)!==gl.FRAMEBUFFER_COMPLETE)throw Error('RemoteFX integer framebuffer unsupported');
    return {texture,framebuffer,w,h};
  }
  destroyTexture(t){if(t){this.gl.deleteFramebuffer(t.framebuffer);this.gl.deleteTexture(t.texture);}}
  reset(w,h){this.cancelQueries();this.destroyTexture(this.presentation);this.presentation=null;for(const s of this.surfaces.values())this.destroyTexture(s);for(const s of this.cache.values())this.destroyTexture(s);this.surfaces.clear();this.cache.clear();this.pixels=0;this.mapping=null;this.size(w,h);}
  size(w,h){if(w<1||h<1||w>this.maxSize||h>this.maxSize||w*h>16777216)throw Error('RemoteFX desktop dimensions unsupported');this.width=w;this.height=h;}
  enableTiming(){this.queryExtension=this.gl.getExtension('EXT_disjoint_timer_query_webgl2');return !!this.queryExtension;}
  cancelQueries(){if(this.queryPoll!==null)clearTimeout(this.queryPoll);this.queryPoll=null;for(const q of this.queries){q.timing.gpuInvalid=true;this.gl.deleteQuery(q.query);}this.queries=[];}
  beginTiming(timing,key){if(!timing||!this.queryExtension)return null;if(this.queries.length>=64){timing.gpuIncomplete=true;return null;}const query=this.gl.createQuery();this.gl.beginQuery(this.queryExtension.TIME_ELAPSED_EXT,query);timing.gpuQueries=(timing.gpuQueries||0)+1;return {query,timing,key};}
  endTiming(q){if(!q)return;this.gl.endQuery(this.queryExtension.TIME_ELAPSED_EXT);this.queries.push(q);if(this.queryPoll===null)this.queryPoll=setTimeout(()=>this.pollQueries(),4);}
  pollQueries(){this.queryPoll=null;const gl=this.gl,ext=this.queryExtension;if(!ext)return;const disjoint=gl.getParameter(ext.GPU_DISJOINT_EXT);this.queries=this.queries.filter(q=>{if(!disjoint&&!gl.getQueryParameter(q.query,gl.QUERY_RESULT_AVAILABLE))return true;if(disjoint)q.timing.gpuInvalid=true;else{q.timing[q.key]=(q.timing[q.key]||0)+gl.getQueryParameter(q.query,gl.QUERY_RESULT)/1e6;q.timing.gpuResolved=(q.timing.gpuResolved||0)+1;}gl.deleteQuery(q.query);return false;});if(this.queries.length)this.queryPoll=setTimeout(()=>this.pollQueries(),4);}
  create(id,w,h){if(this.surfaces.has(id)||this.surfaces.size>=64||this.pixels+w*h>33554432)throw Error('RemoteFX surface limit');const t=this.texture(w,h);this.pixels+=w*h;this.surfaces.set(id,t);const gl=this.gl;gl.bindFramebuffer(gl.FRAMEBUFFER,t.framebuffer);gl.disable(gl.SCISSOR_TEST);gl.clearColor(0,0,0,1);gl.clear(gl.COLOR_BUFFER_BIT);}
  surface(id){const s=this.surfaces.get(id);if(!s)throw Error('Unknown RemoteFX surface');return s;}
  remove(id){const t=this.surfaces.get(id);if(t){this.pixels-=t.w*t.h;this.destroyTexture(t);this.surfaces.delete(id);}if(this.mapping?.id===id)this.mapping=null;}
  rect(s,r){if(r.length!==4||r[0]<0||r[1]<0||r[2]<=r[0]||r[3]<=r[1]||r[2]>s.w||r[3]>s.h)throw Error('RemoteFX rectangle outside surface');return r;}
  fill(id,bgr,rects){const s=this.surface(id),gl=this.gl;gl.bindFramebuffer(gl.FRAMEBUFFER,s.framebuffer);gl.enable(gl.SCISSOR_TEST);gl.clearColor(bgr[2]/255,bgr[1]/255,bgr[0]/255,1);for(const r of rects){this.rect(s,r);gl.scissor(r[0],r[1],r[2]-r[0],r[3]-r[1]);gl.clear(gl.COLOR_BUFFER_BIT);}gl.disable(gl.SCISSOR_TEST);}
  snapshot(id,r){const s=this.surface(id);this.rect(s,r);const t=this.texture(r[2]-r[0],r[3]-r[1]);this.blit(s,r,t,[0,0,t.w,t.h]);return t;}
  blit(from,r,to,d){const gl=this.gl;this.rect(from,r);this.rect(to,d);gl.disable(gl.SCISSOR_TEST);gl.bindFramebuffer(gl.READ_FRAMEBUFFER,from.framebuffer);gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER,to.framebuffer);gl.blitFramebuffer(...r,...d,gl.COLOR_BUFFER_BIT,gl.NEAREST);}
  copy(from,to,r,points){const t=this.snapshot(from,r),dst=this.surface(to);try{for(const p of points)this.blit(t,[0,0,t.w,t.h],dst,[p[0],p[1],p[0]+t.w,p[1]+t.h]);}finally{this.destroyTexture(t);}}
  cachePut(slot,id,r){this.evict(slot);const t=this.snapshot(id,r);if(this.pixels+t.w*t.h>33554432){this.destroyTexture(t);throw Error('RemoteFX cache limit');}this.cache.set(slot,t);this.pixels+=t.w*t.h;}
  cacheCopy(slot,id,points){const t=this.cache.get(slot);if(!t)throw Error('Unknown RemoteFX cache entry');const dst=this.surface(id);for(const p of points)this.blit(t,[0,0,t.w,t.h],dst,[p[0],p[1],p[0]+t.w,p[1]+t.h]);}
  evict(slot){const t=this.cache.get(slot);if(t){this.pixels-=t.w*t.h;this.destroyTexture(t);this.cache.delete(slot);}}
  raw(id,r,bytes){const s=this.surface(id);this.rect(s,r);const rgba=new Uint8Array(bytes.length);for(let i=0;i<bytes.length;i+=4){rgba[i]=bytes[i+2];rgba[i+1]=bytes[i+1];rgba[i+2]=bytes[i];rgba[i+3]=255;}const gl=this.gl;gl.bindTexture(gl.TEXTURE_2D,s.texture);gl.texSubImage2D(gl.TEXTURE_2D,0,r[0],r[1],r[2]-r[0],r[3]-r[1],gl.RGBA,gl.UNSIGNED_BYTE,rgba);}
  upload(slot,packed,shifts){const gl=this.gl;gl.bindTexture(gl.TEXTURE_2D,this.atlas[0].texture);gl.texSubImage2D(gl.TEXTURE_2D,0,(slot%16)*64,Math.floor(slot/16)*64,64,64,gl.RGBA_INTEGER,gl.SHORT,packed);this.quantData.set(shifts,slot*40);}
  prepareProgressive(reduced=0){
    const gl=this.gl;if(!this.progressiveAtlas){this.progressiveAtlas=[this.texture(1024,256,gl.RGBA32I),this.texture(1024,256,gl.RGBA32I)];for(const t of this.progressiveAtlas){gl.bindFramebuffer(gl.FRAMEBUFFER,t.framebuffer);if(gl.checkFramebufferStatus(gl.FRAMEBUFFER)!==gl.FRAMEBUFFER_COMPLETE)throw Error('Progressive integer framebuffer unsupported');}this.progressivePasses=[];this.progressiveColor=this.program(TILE_VERTEX,progressiveColorGLSL);}
    if(!this.progressivePasses[reduced])this.progressivePasses[reduced]=progressiveLevels(reduced).flatMap(level=>[0,1].map(v=>this.program(VERTEX,progressiveGLSL(level,v,reduced))));
  }
  uploadProgressive(slot,packed,packed16=false){if(slot<0||slot>=64)throw Error('Progressive tile limit');this.prepareProgressive();const gl=this.gl;if(packed16&&!this.progressiveInput16)this.progressiveInput16=this.texture(1024,256,gl.RGBA16I);gl.bindTexture(gl.TEXTURE_2D,(packed16?this.progressiveInput16:this.progressiveAtlas[0]).texture);gl.texSubImage2D(gl.TEXTURE_2D,0,(slot%16)*64,Math.floor(slot/16)*64,64,64,gl.RGBA_INTEGER,packed16?gl.SHORT:gl.INT,packed);}
  batchProgressive(count,id,instances,reduced,timing=null,packed16=false){
    if(count<1||count>64)throw Error('Progressive tile limit');this.prepareProgressive(reduced);const gl=this.gl,atlas=this.progressiveAtlas,passes=this.progressivePasses[reduced];gl.disable(gl.SCISSOR_TEST);gl.bindVertexArray(this.vao);const query=this.beginTiming(timing,'gpuReconstructionMs');
    for(let i=0;i<6;i++){const p=passes[i];gl.useProgram(p);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.uniform1i(gl.getUniformLocation(p,'uCount'),count);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,(i===0&&packed16?this.progressiveInput16:atlas[i%2]).texture);gl.bindFramebuffer(gl.FRAMEBUFFER,atlas[(i+1)%2].framebuffer);gl.viewport(0,0,Math.min(count,16)*64,Math.ceil(count/16)*64);gl.drawArrays(gl.TRIANGLES,0,3);}
    if(instances.length){const s=this.surface(id),p=this.progressiveColor;gl.bindFramebuffer(gl.FRAMEBUFFER,s.framebuffer);gl.viewport(0,0,s.w,s.h);gl.useProgram(p);gl.uniform2f(gl.getUniformLocation(p,'uSize'),s.w,s.h);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,atlas[0].texture);gl.bindVertexArray(this.tileVAO);gl.bindBuffer(gl.ARRAY_BUFFER,this.instances);gl.bufferData(gl.ARRAY_BUFFER,new Float32Array(instances),gl.STREAM_DRAW);gl.drawArraysInstanced(gl.TRIANGLE_STRIP,0,4,instances.length/7);}
    this.endTiming(query);if(gl.getError()!==gl.NO_ERROR)throw Error('Progressive GPU reconstruction failed');
  }
  batch(count,id,instances,timing=null){
    const gl=this.gl;gl.disable(gl.SCISSOR_TEST);gl.bindVertexArray(this.vao);
    gl.activeTexture(gl.TEXTURE1);gl.bindTexture(gl.TEXTURE_2D,this.quant.texture);gl.texSubImage2D(gl.TEXTURE_2D,0,0,0,10,count,gl.RGBA_INTEGER,gl.INT,this.quantData.subarray(0,count*40));
    const query=this.beginTiming(timing,'gpuReconstructionMs');
    for(let i=0;i<6;i++){const p=this.passes[i];gl.useProgram(p);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.uniform1i(gl.getUniformLocation(p,'uQuant'),1);gl.uniform1i(gl.getUniformLocation(p,'uCount'),count);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,this.atlas[i%2].texture);gl.bindFramebuffer(gl.FRAMEBUFFER,this.atlas[(i+1)%2].framebuffer);gl.viewport(0,0,Math.min(count,16)*64,Math.ceil(count/16)*64);gl.drawArrays(gl.TRIANGLES,0,3);}
    if(!instances.length){this.endTiming(query);return;}
    const s=this.surface(id),p=this.color;gl.bindFramebuffer(gl.FRAMEBUFFER,s.framebuffer);gl.viewport(0,0,s.w,s.h);gl.useProgram(p);gl.uniform2f(gl.getUniformLocation(p,'uSize'),s.w,s.h);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,this.atlas[0].texture);gl.bindVertexArray(this.tileVAO);gl.bindBuffer(gl.ARRAY_BUFFER,this.instances);gl.bufferData(gl.ARRAY_BUFFER,new Float32Array(instances),gl.STREAM_DRAW);gl.drawArraysInstanced(gl.TRIANGLE_STRIP,0,4,instances.length/7);
    this.endTiming(query);
    if(gl.getError()!==gl.NO_ERROR)throw Error('RemoteFX GPU reconstruction failed');
  }
  stagePresentation(timing=null){const gl=this.gl;if(!this.presentation||this.presentation.w!==this.width||this.presentation.h!==this.height){this.destroyTexture(this.presentation);this.presentation=this.texture(this.width,this.height);}const t=this.presentation,q=this.beginTiming(timing,'gpuSnapshotMs');gl.bindFramebuffer(gl.FRAMEBUFFER,t.framebuffer);gl.disable(gl.SCISSOR_TEST);gl.clearColor(0,0,0,1);gl.clear(gl.COLOR_BUFFER_BIT);if(this.mapping){const m=this.mapping,s=this.surface(m.id);this.blit(s,[0,0,s.w,s.h],t,[m.x,m.y,m.x+m.w,m.y+m.h]);}this.endTiming(q);return t;}
  submit(){this.gl.flush();}
  drawDesktop(t,timing=null){const gl=this.gl;if(this.canvas.width!==t.w||this.canvas.height!==t.h){this.canvas.width=t.w;this.canvas.height=t.h;}gl.bindFramebuffer(gl.FRAMEBUFFER,null);gl.disable(gl.SCISSOR_TEST);gl.viewport(0,0,t.w,t.h);gl.bindVertexArray(this.vao);const p=this.displayProgram;gl.useProgram(p);gl.uniform2f(gl.getUniformLocation(p,'uSize'),t.w,t.h);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,t.texture);const q=this.beginTiming(timing,'gpuPresentationMs');gl.drawArrays(gl.TRIANGLES,0,3);this.endTiming(q);if(gl.getError()!==gl.NO_ERROR)throw Error('RemoteFX GPU presentation failed');}
  presentStaged(timing=null){if(this.presentation)this.drawDesktop(this.presentation,timing);}
  present(timing=null){const gl=this.gl;if(this.canvas.width!==this.width||this.canvas.height!==this.height){this.canvas.width=this.width;this.canvas.height=this.height;}const query=this.beginTiming(timing,'gpuPresentationMs');gl.bindFramebuffer(gl.FRAMEBUFFER,null);gl.disable(gl.SCISSOR_TEST);gl.viewport(0,0,this.canvas.width,this.canvas.height);gl.clearColor(0,0,0,1);gl.clear(gl.COLOR_BUFFER_BIT);
    if(!this.mapping){this.endTiming(query);return;}const m=this.mapping,s=this.surface(m.id),p=this.displayProgram;
    // Copy/scale the mapped surface into a temporary desktop texture when its
    // origin or output size differs; the final pass flips logical top-down rows.
    let t=s,temporary=null;
    if(m.x||m.y||m.w!==s.w||m.h!==s.h||s.w!==this.canvas.width||s.h!==this.canvas.height){temporary=this.texture(this.canvas.width,this.canvas.height);gl.bindFramebuffer(gl.FRAMEBUFFER,temporary.framebuffer);gl.clearColor(0,0,0,1);gl.clear(gl.COLOR_BUFFER_BIT);this.blit(s,[0,0,s.w,s.h],temporary,[m.x,m.y,m.x+m.w,m.y+m.h]);t=temporary;}
    gl.bindFramebuffer(gl.FRAMEBUFFER,null);gl.viewport(0,0,this.canvas.width,this.canvas.height);gl.bindVertexArray(this.vao);gl.useProgram(p);gl.uniform2f(gl.getUniformLocation(p,'uSize'),this.canvas.width,this.canvas.height);gl.uniform1i(gl.getUniformLocation(p,'uInput'),0);gl.activeTexture(gl.TEXTURE0);gl.bindTexture(gl.TEXTURE_2D,t.texture);gl.drawArrays(gl.TRIANGLES,0,3);this.endTiming(query);if(temporary)this.destroyTexture(temporary);
  }
  close(){this.reset(1,1);for(const t of [...this.atlas,...(this.progressiveAtlas||[]),this.progressiveInput16])this.destroyTexture(t);this.destroyTexture(this.quant);for(const p of [...this.passes,...(this.progressivePasses||[]).flat(),this.progressiveColor,this.color,this.displayProgram].filter(Boolean))this.gl.deleteProgram(p);this.gl.deleteBuffer(this.instances);this.gl.deleteVertexArray(this.vao);this.gl.deleteVertexArray(this.tileVAO);}
}

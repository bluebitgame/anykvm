// Compile fixed layouts for normal and Reduce-Extrapolate inverse lifting.
// Coefficients are already dequantized by the persistent C/WASM decoder.
export const progressiveLevels=reduced=>reduced?[[17,9,8,3807],[33,17,16,3007],[64,33,31,0]]:[[16,8,8,3840],[32,16,16,3072],[64,32,32,0]];

export function progressiveGLSL(level,vertical,reduced){
  const [size,low,high,base]=level,hl=low*high,hh=high*high,final=reduced&&size===64;
  const highIndex=vertical?`${base}+(${low}+k)*${size}+row`:`${base}+(row<${low}?0:${2*hl})+(row%${low})*${high}+k`;
  const lowIndex=vertical?`${base}+k*${size}+row`:`${base}+(row<${low}?${2*hl+hh}:${hl})+(row%${low})*${low}+k`;
  return `#version 300 es
precision highp float;precision highp int;precision highp isampler2D;
uniform isampler2D uInput;uniform int uCount;out ivec4 result;
ivec3 readAt(int i,int tile){return texelFetch(uInput,ivec2((tile%16)*64+i%64,(tile/16)*64+i/64),0).rgb;}
ivec3 highAt(int k,int row,int tile){${final?`if(k>=${high})return ivec3(0);`:''}k=clamp(k,0,${high-1});return readAt(${highIndex},tile);}
ivec3 evenAt(int k,int row,int tile){k=min(k,${low-1});return readAt(${lowIndex},tile)-((highAt(k-1,row,tile)+highAt(k,row,tile)+1)>>1);}
void main(){ivec2 p=ivec2(gl_FragCoord.xy);int tile=p.x/64+(p.y/64)*16,i=(p.y%64)*64+p.x%64;
if(tile>=uCount){result=ivec4(0);return;}if(i<${base}){result=ivec4(readAt(i,tile),0);return;}
int j=i-${base},x=j%${size},y=j/${size},k=${vertical?'y':'x'}/2,row=${vertical?'x':'y'};ivec3 v=evenAt(k,row,tile);
if((${vertical?'y':'x'}&1)!=0)v=2*highAt(k,row,tile)+((v+evenAt(k+1,row,tile))>>1);result=ivec4(v,0);}`;
}

// Exact signed 64-bit products using portable 16-bit limbs. This avoids both
// int32 overflow and float rounding in clipped/high-quantization tiles.
const GLSL64=`
uvec2 add64(uvec2 a,uvec2 b){uint lo=a.x+b.x;return uvec2(lo,a.y+b.y+uint(lo<a.x));}
uvec2 mul64(int v,int k){uint a=uint(v<0?-v:v),b=uint(k<0?-k:k),p=(a&65535u)*(b&65535u),m=(a>>16)*(b&65535u)+(a&65535u)*(b>>16),lo=p+(m<<16);uvec2 r=uvec2(lo,(a>>16)*(b>>16)+(m>>16)+uint(lo<p));if((v<0)!=(k<0)){r=~r;r.x++;r.y+=uint(r.x==0u);}return r;}
int shift21(uvec2 v){return int((v.x>>21)|(v.y<<11));}
ivec3 progressiveBGR(ivec3 v){uvec2 y=mul64(v.x+4096,65536);return clamp(ivec3(shift21(add64(y,mul64(v.y,116130))),shift21(add64(add64(y,mul64(v.y,-22554)),mul64(v.z,-46802))),shift21(add64(y,mul64(v.z,91881)))),ivec3(0),ivec3(255));}
`;
export const progressiveColorGLSL=`#version 300 es
precision highp float;precision highp int;precision highp isampler2D;
uniform isampler2D uInput;in vec2 coord;flat in int tile;out vec4 result;
${GLSL64}
void main(){ivec3 v=texelFetch(uInput,ivec2(coord)+ivec2((tile%16)*64,(tile/16)*64),0).rgb;result=vec4(vec3(progressiveBGR(v).zyx)/255.,1.);}`;

const WGSL64=`
fn add64(a:vec2<u32>,b:vec2<u32>)->vec2<u32>{let lo=a.x+b.x;return vec2<u32>(lo,a.y+b.y+select(0u,1u,lo<a.x));}
fn mul64(v:i32,k:i32)->vec2<u32>{let a=u32(abs(v));let b=u32(abs(k));let p=(a&65535u)*(b&65535u);let m=(a>>16u)*(b&65535u)+(a&65535u)*(b>>16u);let lo=p+(m<<16u);var r=vec2<u32>(lo,(a>>16u)*(b>>16u)+(m>>16u)+select(0u,1u,lo<p));if((v<0)!=(k<0)){r=~r;r.x+=1u;r.y+=select(0u,1u,r.x==0u);}return r;}
fn shift21(v:vec2<u32>)->i32{return bitcast<i32>((v.x>>21u)|(v.y<<11u));}
fn progressiveBGR(v:vec3<i32>)->vec3<i32>{let y=mul64(v.x+4096,65536);return clamp(vec3<i32>(shift21(add64(y,mul64(v.y,116130))),shift21(add64(add64(y,mul64(v.y,-22554)),mul64(v.z,-46802))),shift21(add64(y,mul64(v.z,91881)))),vec3<i32>(0),vec3<i32>(255));}
`;
function wgslLift(level,vertical,reduced){
  const [size,low,high,base]=level,hl=low*high,hh=high*high,final=reduced&&size===64,name=`${vertical?'v':'h'}${size}`,count=Math.ceil(size*size/256);
  const highIndex=vertical?`${base}+(${low}+k)*${size}+row`:`${base}+select(${2*hl},0,row<${low})+(row%${low})*${high}+k`;
  const lowIndex=vertical?`${base}+k*${size}+row`:`${base}+select(${hl},${2*hl+hh},row<${low})+(row%${low})*${low}+k`;
  return `fn hi_${name}(inputK:i32,row:i32)->i32{${final?`if(inputK>=${high}){return 0;}`:''}let k=clamp(inputK,0,${high-1});return tile[${highIndex}];}
fn e_${name}(inputK:i32,row:i32)->i32{let k=min(inputK,${low-1});return tile[${lowIndex}]-((hi_${name}(k-1,row)+hi_${name}(k,row)+1)>>1u);}
fn ${name}(lane:u32){var values:array<i32,${count}>;for(var j=0u;j<${count}u;j++){let i=${base}u+lane+256u*j;if(i<4096u){let p=i32(i)-${base};let x=p%${size};let y=p/${size};let k=${vertical?'y':'x'}/2;let row=${vertical?'x':'y'};var v=e_${name}(k,row);if((${vertical?'y':'x'}&1)!=0){v=2*hi_${name}(k,row)+((v+e_${name}(k+1,row))>>1u);}values[j]=v;}}
workgroupBarrier();for(var j=0u;j<${count}u;j++){let i=${base}u+lane+256u*j;if(i<4096u){tile[i]=values[j];}}workgroupBarrier();}`;
}
export function progressiveReconstructionShader(reduced){
  const levels=progressiveLevels(reduced),stages=levels.flatMap(level=>[wgslLift(level,false,reduced),wgslLift(level,true,reduced)]).join('\n');
  const calls=levels.map(([s])=>`h${s}(lane);v${s}(lane);`).join('');
  const components=[0,1,2].map(c=>`{for(var j=0u;j<16u;j++){let i=lane+256u*j;tile[i]=coefficients[group.x*16384u+i*4u+${c}u];}workgroupBarrier();${calls}for(var j=0u;j<16u;j++){colors[j][${c}]=tile[lane+256u*j];}workgroupBarrier();}`).join('\n');
  return `@group(0) @binding(0) var<storage,read> coefficients:array<i32>;
@group(0) @binding(1) var output:texture_storage_2d<rgba8unorm,write>;
var<workgroup> tile:array<i32,4096>;
${WGSL64}
${stages}
@compute @workgroup_size(256) fn main(@builtin(local_invocation_index) lane:u32,@builtin(workgroup_id) group:vec3<u32>){var colors:array<vec3<i32>,16>;${components}
for(var j=0u;j<16u;j++){let i=lane+256u*j;let bgr=progressiveBGR(colors[j]);textureStore(output,vec2<i32>(i32(group.x%16u)*64+i32(i%64u),i32(group.x/16u)*64+i32(i/64u)),vec4<f32>(vec3<f32>(bgr.zyx)/255.,1.));}}`;
}

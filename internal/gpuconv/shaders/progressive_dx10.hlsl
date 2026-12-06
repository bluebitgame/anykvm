// DX10 RemoteFX preprocessing only. DWT, quantization and entropy run on CPU.
Texture2D<float4> picture : register(t3);
Texture2D<float> work : register(t0);
Texture2D<uint> history : register(t4);
Texture2D<float4> previousPicture : register(t5);
Texture2D<uint> compactRanks : register(t6);
Texture2D<uint2> copyHints : register(t7);
Texture2D<float4> firstMetadata : register(t8);
Texture2D<uint> comparisonTiles : register(t9);
cbuffer DirtyRange : register(b2) {uint4 dirtyTileRange;}
SamplerState dirtySampler : register(s0);
cbuffer Settings : register(b0) { uint4 shape; uint4 layout; uint4 sourceSize; uint4 viewport; }
#ifndef BK_DX10_TRUST_COPY
#define BK_DX10_TRUST_COPY 0
#endif
#ifndef BK_DX10_REDUCTION_LOG2
#define BK_DX10_REDUCTION_LOG2 1
#endif
#ifndef BK_DX10_COMPARE_LOG2
#define BK_DX10_COMPARE_LOG2 1
#endif
#ifndef BK_DX10_SAMPLE_DIRECT
#define BK_DX10_SAMPLE_DIRECT 0
#endif
#if !BK_DX10_SAMPLE_DIRECT
cbuffer SamplingGeometry : register(b1) {float4 sampleRowX;float4 sampleRowY;};
#endif
struct Vertex {float4 position:SV_Position;};
Vertex fullscreen(uint id:SV_VertexID){Vertex v;v.position=float4(id==2?3:-1,id==1?3:-1,0,1);return v;}
Vertex tileVertex(uint tile,uint corner) {
 Vertex v;uint rows=(shape.x+layout.x-1)/layout.x;
 uint2 coord=uint2(tile%layout.x,tile/layout.x);
 uint2 uv=uint2(corner==1||corner>=4,corner==2||corner==3||corner==5);
 float2 p=(float2(coord)+float2(uv))/float2(layout.x,rows);
 v.position=float4(p*float2(2,-2)+float2(-1,1),0,1);return v;
}
// One quad per authoritative dirty target. The same normalized geometry works
// for comparison and every reduction mip, without a pixel-shader dirty branch.
Vertex dirtyVertex(uint id:SV_VertexID) {
 uint rank=id/6;uint tile=comparisonTiles.Load(int3(rank%32,rank/32,0));
 return tileVertex(tile,id%6);
}
// Rectangle specialization culls geometry before any image sampling.
Vertex rectangleVertex(uint id:SV_VertexID) {
 uint rank=id/6,columns=dirtyTileRange.z-dirtyTileRange.x;
 uint tile=(dirtyTileRange.y+rank/columns)*((shape.z+63)/64)+dirtyTileRange.x+rank%columns;
 return tileVertex(tile,id%6);
}
float3 sampleImage(Texture2D<float4> image,uint tile,uint2 local){
 uint2 dest=min(uint2(tile%((shape.z+63)/64)*64+local.x,tile/((shape.z+63)/64)*64+local.y),shape.zw-1);
#if BK_DX10_SAMPLE_DIRECT
 return image.Load(int3(dest,0)).rgb*255.0;
#else
 float2 uv=mad(float(dest.x)+0.5,float2(sampleRowX.x,sampleRowY.x),
     mad(float(dest.y)+0.5,float2(sampleRowX.y,sampleRowY.y),float2(sampleRowX.z,sampleRowY.z)));
 float inside=float(all(dest>=viewport.xy)&&all(dest<viewport.xy+viewport.zw));
 return image.SampleLevel(dirtySampler,uv,0).rgb*(255.0*inside);
#endif
}
float3 sampleRGB(uint tile,uint2 local){return sampleImage(picture,tile,local);}
#ifndef BK_DX10_EXPORT_LINEAR
#define BK_DX10_EXPORT_LINEAR 0
#endif
#ifndef BK_DX10_MRT8_TRANSPOSE
#define BK_DX10_MRT8_TRANSPOSE 0
#endif
// Transposed specialization packs four vertical samples into each RGBA word.
// Both variants preserve ICT quantization and use identical readback storage.
struct MRT8 { float4 y:SV_Target0; float4 cb:SV_Target1; float4 cr:SV_Target2; };
MRT8 packMRT8(uint tile,uint word) {
 MRT8 o;o.y=0;o.cb=0;o.cr=0;uint pixel=word*4;
 [unroll]for(uint lane=0;lane<4;lane++) {
  #if BK_DX10_MRT8_TRANSPOSE
  uint2 local=uint2((pixel+lane)/64,(pixel+lane)%64);
#else
  uint2 local=uint2((pixel+lane)%64,(pixel+lane)/64);
#endif
  float3 rgb=round(sampleRGB(tile,local));
  float3 ict=floor(float3(dot(rgb,float3(9798,19235,3735)),dot(rgb,float3(-5535,-10868,16403)),dot(rgb,float3(16377,-13714,-2663)))/1024.0);
  ict.x-=4096.0;
  // Round to a signed step-32 lattice. Code 128 represents zero chroma.
  float3 code=clamp(floor((ict+4112.0)/32.0),0.0,255.0)/255.0;
  o.y[lane]=code.x;o.cb[lane]=code.y;o.cr[lane]=code.z;
 }
 return o;
}
float compareRetained(Vertex v):SV_Target{
 const uint size=1u<<BK_DX10_COMPARE_LOG2;
 uint2 origin=uint2(v.position.xy)*size;uint tile=(origin.y/64)*layout.x+origin.x/64;
 if(tile>=shape.x)return 0;
#if BK_DX10_TRUST_COPY
 uint2 trustedOrigin=uint2(tile%((shape.z+63)/64),tile/((shape.z+63)/64))*64;
 if(layout.y!=0 && any(copyHints.Load(int3(tile%layout.x,tile/layout.x,0))!=trustedOrigin))return float(128u)/255.0;
#endif
 uint flags=sourceSize.w!=0?1u:0u;
#if BK_DX10_COMPARE_DIRECT
 uint columns=(shape.z+63)/64;
 uint2 tileOrigin=uint2(tile%columns,tile/columns)*64;
 uint2 proposed=copyHints.Load(int3(tile%layout.x,tile/layout.x,0));
 // A zero displacement uses the same address expression as a translated tile.
 // Multiplication masks an unbound/stale hint texture without an image branch.
 flags|=layout.y!=0?(proposed.x&0x40000000u)!=0?1u:0u:0u;
 proposed.x&=0x3fffffffu;
 uint2 copySource=tileOrigin+(proposed-tileOrigin)*uint(layout.y!=0);
 uint2 base=tileOrigin+origin%64;
 float3 reference=picture.Load(int3(min(tileOrigin,shape.zw-1),0)).rgb;
#else
 uint3 reference=uint3(round(sampleRGB(tile,uint2(0,0))));
#endif
 [unroll]for(uint y=0;y<size;y++)[unroll]for(uint x=0;x<size;x++){
#if BK_DX10_COMPARE_DIRECT
  uint2 pos=min(base+uint2(x,y),shape.zw-1);
  float3 current=picture.Load(int3(pos,0)).rgb;
  uint2 sourcePos=min(copySource+(origin%64)+uint2(x,y),shape.zw-1);
  flags|=any(current!=previousPicture.Load(int3(sourcePos,0)).rgb)?1u:0u;
  flags|=any(current!=reference)?4u:0u;
  flags|=any(current.rg!=current.gb)?8u:0u;
#else
  uint2 local=(origin+uint2(x,y))%64;
  float3 current=sampleRGB(tile,local);
  if(sourceSize.w==0)flags|=any(current!=sampleImage(previousPicture,tile,local))?1u:0u;
  flags|=any(uint3(round(current))!=reference)?2u:0u;
  flags|=any(current.rg!=current.gb)?8u:0u;
#endif
 }
 // R8 audit: bit0 first mismatch, bit1 second mismatch, bit2 nonuniform,
 // bit3 any non-gray pixel (R!=G or G!=B). Alpha is intentionally ignored.
 return float(flags)/255.0;
}
struct Comparison {uint rgb:SV_Target0;float changed:SV_Target1;};
Comparison compareTile(Vertex v){
 uint2 p=uint2(v.position.xy);uint tile=(p.y/64)*layout.x+p.x/64;
 uint3 rgb=uint3(round(sampleRGB(min(tile,shape.x-1),p%64)));
 Comparison result;result.rgb=rgb.x|(rgb.y<<8)|(rgb.z<<16);
 uint3 reference=uint3(round(sampleRGB(min(tile,shape.x-1),uint2(0,0))));
 uint flags=(sourceSize.w!=0 || result.rgb!=history.Load(int3(p,0)))?1u:0u;
#if BK_DX10_COMPARE_DIRECT
 flags|=any(rgb!=reference)?4u:0u;
#else
 flags|=any(rgb!=reference)?2u:0u;
#endif
 flags|=any(rgb.rg!=rgb.gb)?8u:0u;
 result.changed=tile<shape.x?float(flags)/255.0:0;
 return result;
}
uint reduceFlags(float2 position){
 const uint size=1u<<BK_DX10_REDUCTION_LOG2;
 uint2 p=uint2(position)*size;uint flags=0;uint width,height;work.GetDimensions(width,height);
 // Gather preserves each R8 code before bitwise OR. Filtering packed bits
 // would mix the independent changed and nonuniform flags.
 [unroll]for(uint y=0;y<size;y+=2)[unroll]for(uint x=0;x<size;x+=2)
 {
  uint4 codes=uint4(work.Gather(dirtySampler,(float2(p+uint2(x,y))+1.0)/float2(width,height))*255.0+0.5);
  flags|=codes.x|codes.y|codes.z|codes.w;
 }
 return flags;
}
float reduceDirty(Vertex v):SV_Target{return float(reduceFlags(v.position.xy))/255.0;}
// One RGBA8 texel stores logical ARGB: R=result, GBA=FillColor RGB.
// Result bits: 0 primary mismatch, 1 secondary mismatch, 2 nonuniform,
// 3 non-gray, 4 Copy, 5 Fill, 6 Encode, 7 Trusted comparison bypass.
float4 packTileResult(uint result,float3 fillColor){return float4(float(result),fillColor)/255.0;}
float4 reduceTile(Vertex v):SV_Target {
 uint2 p=uint2(v.position.xy);uint tile=p.y*layout.x+p.x;
 uint flags=reduceFlags(v.position.xy);
#if !BK_DX10_COMPARE_DIRECT
 flags=(flags&~6u)|((flags&2u)<<1);
#endif
 bool changed=tile<shape.x&&(flags&1u)!=0,solid=(flags&4u)==0;
 uint result=flags&143u;float3 fillColor=0;
 if(changed){if(solid){result|=32u;fillColor=round(sampleRGB(tile,uint2(0,0)));}else result|=64u;}
#if BK_DX10_COMPARE_DIRECT
 uint columns=(shape.z+63)/64;uint2 dest=uint2(tile%columns,tile/columns)*64;
 uint2 proposed=copyHints.Load(int3(p,0));proposed.x&=0x3fffffffu;
 uint2 primary=dest+(proposed-dest)*uint(layout.y!=0);
 if(!changed && any(primary!=dest))result|=16u;
#endif
 return packTileResult(result,fillColor);
}
// Diagnostic second-pass entries use the same RGBA target and result bits.
uint metadataWord(uint2 coord) {
 float4 pixel=firstMetadata.Load(int3(coord,0));uint a=uint(round(pixel.r*255.0));
 uint action=(a&64u)!=0?1u:(a&32u)!=0?3u:(a&16u)!=0?2u:0u;
 uint3 rgb=uint3(round(pixel.gba*255.0));
 return action<<24|(action==3?rgb.z|(rgb.y<<8)|(rgb.x<<16):(a&15u)<<8);
}
float4 metadataPixel(uint metadata,uint extra) {
 uint action=metadata>>24,flags=(metadata>>8)&15u;
 float3 rgb=0;
 if(action==3){rgb=float3((metadata>>16)&255u,(metadata>>8)&255u,metadata&255u);flags=32u;}
 else flags|=action==1||action==4?64u:action==2?16u:0u;
 return packTileResult(flags|extra,rgb);
}
// A separate gated pass reads the prior source only for failed non-solid
// tiles. Current winners, Fill and unchanged tiles perform no image loads.
Vertex priorTileVertex(uint tile,uint corner) {
 Vertex v;v.position=float4(2,2,0,1);
 if(tile>=shape.x)return v;
 uint2 coord=uint2(tile%layout.x,tile/layout.x);
 uint rows=(shape.x+layout.x-1)/layout.x;
 uint action=metadataWord(coord)>>24;
 if(action!=1&&action!=4)return v;
 if(copyHints.Load(int3(coord.x,coord.y+rows,0)).x==0xffffffff)return v;
 return tileVertex(tile,corner);
}
Vertex priorVertex(uint id:SV_VertexID){return priorTileVertex(id/6,id%6);}
Vertex priorDirtyVertex(uint id:SV_VertexID) {
 uint rank=id/6;return priorTileVertex(comparisonTiles.Load(int3(rank%32,rank/32,0)),id%6);
}
float comparePrior(Vertex v):SV_Target {
 const uint size=1u<<BK_DX10_COMPARE_LOG2;
 uint2 origin=uint2(v.position.xy)*size;
 uint tile=(origin.y/64)*layout.x+origin.x/64;
 if(tile>=shape.x)return 0;
 uint2 coord=uint2(tile%layout.x,tile/layout.x);
 uint2 prior=copyHints.Load(int3(coord.x,coord.y+(shape.x+layout.x-1)/layout.x,0));
 uint columns=(shape.z+63)/64;
 uint2 base=uint2(tile%columns,tile/columns)*64+origin%64;
 uint flags=0;
 [unroll]for(uint y=0;y<size;y++)[unroll]for(uint x=0;x<size;x++) {
  float3 current=picture.Load(int3(base+uint2(x,y),0)).rgb;
  flags|=any(current!=previousPicture.Load(int3(prior+origin%64+uint2(x,y),0)).rgb)?2u:0u;
 }
 return float(flags)/255.0;
}
// Fullscreen reference retains its eligibility branch for the paired control.
float comparePriorReference(Vertex v):SV_Target {
 const uint size=1u<<BK_DX10_COMPARE_LOG2;
 uint2 origin=uint2(v.position.xy)*size;
 uint tile=(origin.y/64)*layout.x+origin.x/64;
 if(tile>=shape.x)return 0;
 uint2 coord=uint2(tile%layout.x,tile/layout.x);
 uint action=metadataWord(coord)>>24;
 if(action!=1&&action!=4)return 0;
 if(copyHints.Load(int3(coord.x,coord.y+(shape.x+layout.x-1)/layout.x,0)).x==0xffffffff)return 0;
 return comparePrior(v);
}
float4 reducePrior(Vertex v):SV_Target {
 uint2 coord=uint2(v.position.xy);uint metadata=metadataWord(coord);
 uint action=metadata>>24,flags=reduceFlags(v.position.xy);
 uint2 source=copyHints.Load(int3(coord.x,coord.y+(shape.x+layout.x-1)/layout.x,0));
 uint tile=coord.y*layout.x+coord.x,columns=(shape.z+63)/64;
 bool moved=any(source!=uint2(tile%columns,tile/columns)*64);
 if((action==1||action==4)&&source.x!=0xffffffff){
  uint audit=((metadata>>8)&15u)|(flags&2u);
  metadata=(flags&2u)==0?(moved?0x02000000u:0):0x04000000u;metadata|=audit<<8;
 }
 uint trusted=uint(round(firstMetadata.Load(int3(coord,0)).r*255.0))&128u;
 return metadataPixel(metadata,trusted);
}
// Small metadata-only inclusive scan. Row scan followed by preceding-row sums
// needs two PS passes, independent of the number of Tiles (at most512).
#ifndef BK_DX10_METADATA_GATHER
#define BK_DX10_METADATA_GATHER 0
#endif
uint prefixRow(Vertex v):SV_Target {
 uint2 p=uint2(v.position.xy);uint width,height;firstMetadata.GetDimensions(width,height);
 uint sum=0;
#if BK_DX10_METADATA_GATHER
 for(uint x=0;x<=p.x;x+=2) {
  uint4 flags=uint4(round(firstMetadata.Gather(dirtySampler,float2(x+1,p.y+1)/float2(width,height))*255.0));
  sum+=(flags.w&64u)!=0?1u:0u;
  sum+=uint(x+1<=p.x)*uint((flags.z&64u)!=0);
 }
#else
 for(uint x=0;x<=p.x;x++){uint flags=uint(round(firstMetadata.Load(int3(x,p.y,0)).r*255.0));sum+=(flags&64u)!=0?1u:0u;}
#endif
 return sum;
}
uint prefixTile(Vertex v):SV_Target {
 uint2 p=uint2(v.position.xy);uint width,height;compactRanks.GetDimensions(width,height);
 uint sum=compactRanks.Load(int3(p,0));
 for(uint y=0;y<p.y;y++)sum+=compactRanks.Load(int3(width-1,y,0));
 return sum;
}
#ifndef BK_DX10_COMPACT_NARROW_LIMIT
#define BK_DX10_COMPACT_NARROW_LIMIT 0
#endif
#ifndef BK_DX10_COMPACT_TILE_ROWS
#define BK_DX10_COMPACT_TILE_ROWS 64
#endif
#ifndef BK_DX10_COMPACT_WIDE_ROWS
#define BK_DX10_COMPACT_WIDE_ROWS 1
#endif
#ifndef BK_DX10_COMPACT_SINGLE_TRIANGLE
#define BK_DX10_COMPACT_SINGLE_TRIANGLE 0
#endif
struct CompactVertex {float4 position:SV_Position;nointerpolation uint tile:TEXCOORD0;};
CompactVertex compactVertex(uint id:SV_VertexID) {
 bool single=BK_DX10_COMPACT_SINGLE_TRIANGLE && layout.x==0;
 CompactVertex v;v.tile=single?id/3:id/6;v.position=float4(2,2,0,1);
 uint width,height;compactRanks.GetDimensions(width,height);
 uint prefix=compactRanks.Load(int3(v.tile%width,v.tile/width,0));
 uint previous=v.tile?compactRanks.Load(int3((v.tile-1)%width,(v.tile-1)/width,0)):0;
 uint total=compactRanks.Load(int3((shape.x-1)%width,(shape.x-1)/width,0));
 bool narrow=total<=BK_DX10_COMPACT_NARROW_LIMIT;
 if(prefix==previous||narrow!=(layout.x!=0))return v;
 uint rank=prefix-1,corner=single?id%3:id%6;
 uint2 uv=uint2(corner==1||corner>=4,corner==2||corner==3||corner==5);
 float2 p;
 if(single) {
  // Spread the oversize triangle on both sides of the viewport. Its vertical
  // extent excludes neighboring Tile sample centers, with 0.1px clearance.
  float2 local=corner==0?float2(-1.1,-0.4):corner==1?float2(2.1,-0.4):float2(0.5,2.4);
  p=float2(local.x*layout.y,rank*2+local.y);
 }else p=narrow?float2(uv.x*64,(rank+uv.y)*BK_DX10_COMPACT_TILE_ROWS):float2(uv.x*layout.y,(rank+uv.y)*BK_DX10_COMPACT_WIDE_ROWS);
 v.position=float4(p/float2(layout.yz)*float2(2,-2)+float2(-1,1),0,1);return v;
}
uint compactWord(float4 position,uint rows) {
 uint2 p=uint2(position.xy);
#if BK_DX10_EXPORT_LINEAR
 return (p.y%BK_DX10_COMPACT_WIDE_ROWS)*(64*rows/BK_DX10_COMPACT_WIDE_ROWS)+p.x;
#else
 return (p.y%rows)*64+p.x;
#endif
}
uint compactBGRA(CompactVertex v):SV_Target {
 uint pixel=compactWord(v.position,64);
 uint3 rgb=uint3(round(sampleRGB(v.tile,uint2(pixel%64,pixel/64))));
 return rgb.z|(rgb.y<<8)|(rgb.x<<16)|0xff000000u;
}
MRT8 compactMRT8(CompactVertex v) {
 return packMRT8(v.tile,compactWord(v.position,16));
}

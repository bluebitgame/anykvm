// Immutable GPU snapshot -> fitted BGRA, plus exact 64x64 dirty flags.
// Queued graphs commit in submission order; the sender must preserve that order.
#ifdef __spirv__
#define BIND(n) [[vk::binding(n, 0)]]
BIND(0) ByteAddressBuffer sourcePixels : register(t0);
#else
#define BIND(n)
BIND(0) Texture2D<float4> sourceTexture : register(t0);
#endif
BIND(1) ByteAddressBuffer surfaceParameters : register(t1);
BIND(2) RWByteAddressBuffer currentPixels : register(u0);
BIND(3) RWByteAddressBuffer previousPixels : register(u1);
BIND(4) RWStructuredBuffer<uint> dirtyTiles : register(u2);
BIND(5) RWStructuredBuffer<uint> tileQuality : register(u3);
#if BK_FRAME_FLOAT_PIXELS
#ifdef __spirv__
BIND(8) Texture2D<float4> sampledSource;
BIND(9) SamplerState sourceSampler;
#else
SamplerState sourceSampler : register(s0);
#endif
BIND(10) cbuffer SamplingGeometry : register(b0) {float4 sampleRowX;float4 sampleRowY;};
#endif
uint sp(uint i) { return surfaceParameters.Load(i*4); }
uint rawPixel(uint x,uint y) {
#ifdef __spirv__
#ifdef BK_FRAME_NV12
    uint ya=y*sp(2)+x,ua=sp(2)*sp(1)+(y/2)*sp(2)+(x/2)*2;
    uint yy=(sourcePixels.Load(ya&~3u)>>((ya&3)*8))&255u;
    uint uv=(sourcePixels.Load(ua&~3u)>>((ua&3)*8))&65535u;
    return yy|(uv<<8);
#else
    return sourcePixels.Load(y*sp(2)+x*4)&0xffffff;
#endif
#else
    uint3 bgr=uint3(floor(sourceTexture.Load(int3(x,y,0)).bgr*255.0+0.5));
    return bgr.x|(bgr.y<<8)|(bgr.z<<16);
#endif
}
#define BK_SAMPLE_OUT(name) out uint name
#define BK_SAMPLE_WIDTH sp(0)
#define BK_SAMPLE_HEIGHT sp(1)
#define BK_SAMPLE_ROTATION sp(3)
#define BK_SAMPLE_OUTPUT_WIDTH sp(4)
#define BK_SAMPLE_OUTPUT_HEIGHT sp(5)
#define BK_SAMPLE_CROP_X 0
#define BK_SAMPLE_CROP_Y 0
#define BK_SAMPLE_FIT_X sp(6)
#define BK_SAMPLE_FIT_Y sp(7)
#define BK_SAMPLE_FIT_WIDTH sp(8)
#define BK_SAMPLE_FIT_HEIGHT sp(9)
#define BK_SAMPLE_READ(x,y) rawPixel(x,y)
// ANYKVM_PIXEL_SAMPLER
uint compareWidth() { return sp(4); }
uint compareHeight() { return sp(5); }
uint compareForce() { return sp(10); }
uint packedComparePixel(uint x,uint y) {
#ifdef BK_FRAME_NV12
    if(x<sp(6)||y<sp(7)||x>=sp(6)+sp(8)||y>=sp(7)+sp(9))return 0xff808010u;
    uint cx=x&~1u,cy=y&~1u;
    uint uv=(cx<sp(6)||cy<sp(7)||cx>=sp(6)+sp(8)||cy>=sp(7)+sp(9))?0x808000u:fittedPixel(cx,cy)&0xffff00u;
    return (fittedPixel(x,y)&255u)|uv;
#else
    return fittedPixel(x,y);
#endif
}
#if BK_FRAME_FLOAT_PIXELS
float3 comparePixel(uint x,uint y) {
    #if BK_SAMPLE_DIRECT
#ifdef __spirv__
    uint p=sourcePixels.Load(y*sp(2)+x*4);return float3((p>>16)&255,(p>>8)&255,p&255)*(1.0/255.0);
#else
    return sourceTexture.Load(int3(x,y,0)).rgb;
#endif
#else
    float2 uv=mad(float(x)+0.5,float2(sampleRowX.x,sampleRowY.x),mad(float(y)+0.5,float2(sampleRowX.y,sampleRowY.y),float2(sampleRowX.z,sampleRowY.z)));
#ifdef __spirv__
    return sampledSource.SampleLevel(sourceSampler,uv,0).rgb;
#else
    return sourceTexture.SampleLevel(sourceSampler,uv,0).rgb;
#endif
#endif
}
uint packCompareColor(float3 rgb){uint3 c=uint3(round(rgb*255.0));return c.z|(c.y<<8)|(c.x<<16);}
float3 previousColor(uint pixel){return asfloat(previousPixels.Load3(pixel*12));}
void compareStore(uint offset,float3 pixel){currentPixels.Store3((offset/4)*12,asuint(pixel));}
#else
uint comparePixel(uint x,uint y){return packedComparePixel(x,y);}
uint previousColor(uint pixel){return previousPixels.Load(pixel*4);}
void compareStore(uint offset,uint pixel){currentPixels.Store(offset,pixel);}
#endif
#if BK_FRAME_FLOAT_PIXELS
float3
#else
uint
#endif
comparePrevious(uint offset) {
    if ((sp(11)&1)!=0) {
        uint x=(offset/4)%sp(4),y=(offset/4)/sp(4);
        uint tile=(y/64)*((sp(4)+63)/64)+x/64;
        uint sx=sp(12+tile*2),sy=sp(13+tile*2);
        if(sx!=0xffffffff)offset=((sy+y%64)*sp(4)+sx+x%64)*4;
    }
    return previousColor(offset/4);
}
void compareFlag(uint index,uint dirty) { dirtyTiles[index]=dirty; }
// ANYKVM_TILE_COMPARE

#define BK_FRAME_CONSTANT static const
#define BK_FRAME_PLAN dirtyTiles
#define BK_FRAME_QUALITY(i) tileQuality[i]
#define BK_FRAME_HAS_MOVES ((sp(11)&1)!=0)
#define BK_FRAME_SOURCE_X(i) sp(12+(i)*2)
#define BK_FRAME_SOURCE_Y(i) sp(13+(i)*2)
#define BK_FRAME_META(i) currentPixels.Load((i)*4)
#define BK_FRAME_META_STORE(i,value) currentPixels.Store((i)*4,value)
#define BK_FRAME_HAS_DAMAGE ((sp(11)&2)!=0)
#define BK_FRAME_DAMAGE_TILE(i) sp(13+((sp(11)&1)?(((sp(4)+63)/64)*((sp(5)+63)/64)*2):0)+(i))
// ANYKVM_FRAME_POLICY
uint frameTiles() {return ((sp(4)+63)/64)*((sp(5)+63)/64);}
uint frameOption(uint i) {uint base=12+((sp(11)&1)!=0?frameTiles()*2:0);return sp(base+((sp(11)&2)!=0?1+sp(base):0)+i);}
#ifndef BK_FRAME_THREADS
#define BK_FRAME_THREADS 64
#endif
[numthreads(BK_FRAME_THREADS,1,1)]
void framePlan(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    #undef BK_COMPARE_PREVIOUS
    #undef BK_COMPARE_SOLID
    #define BK_COMPARE_PREVIOUS(offset,i) previousColor(sx==0xffffffff?offset/4:(sy+i/64)*sp(4)+sx+i%64)
    #define BK_COMPARE_SOLID 1
    uint first=frameOption(1),budget=frameOption(0);
    // ANYKVM_FRAME_ANALYZE
}
[numthreads(64,1,1)]
void idlePlan(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    uint i=group.x*64+lane,n=frameTiles(),budget=frameOption(0);
    // ANYKVM_FRAME_IDLE
}
// Selection binds all metadata UAVs together; pixel UAV aliases are inactive.
BIND(6) RWByteAddressBuffer selected75 : register(u4);
BIND(7) RWByteAddressBuffer selected100 : register(u5);
uint queueMeta(uint phase,uint i){return phase==0?currentPixels.Load(i*4):phase==1?selected75.Load(i*4):selected100.Load(i*4);}
void queueStore(uint phase,uint i,uint v){if(phase==0)currentPixels.Store(i*4,v);else if(phase==1)selected75.Store(i*4,v);else selected100.Store(i*4,v);}
#define BK_FRAME_QUEUE_META(phase,i) queueMeta(phase,i)
#define BK_FRAME_QUEUE_STORE(phase,i,value) queueStore(phase,i,value)
#define BK_FRAME_QUEUE_BARRIER AllMemoryBarrierWithGroupSync()
#define BK_FRAME_SIMPLE_SHARED 0
// HLSL has separate cooperative/independent entries rather than Metal's
// additional sparse dispatch, so a tiny list uses its cooperative grid here.
#define BK_FRAME_FIX_ENTROPY(phase,count,limit,args) if(phase==0&&limit>=128&&count<=8)BK_FRAME_PLAN[args+3]=count
groupshared uint queueCounts[256];
[numthreads(64,1,1)]
void selectTiles(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    // ANYKVM_FRAME_COLLECT
}

// Selection metadata replaces currentPixels; previousPixels binds this capture.
#define BK_EXPORT_META(i) currentPixels.Load((i)*4)
#define BK_EXPORT_WIDTH sp(4)
#define BK_EXPORT_HEIGHT sp(5)
#define BK_EXPORT_INFO(i,v) tileQuality[i]=v
#define BK_EXPORT_PIXEL(i,v) dirtyTiles[i]=v
#define BK_EXPORT_READ(i) previousPixels.Load((i)*4)

// ANYKVM_PLANAR_COLOR
#ifdef BK_FRAME_NV12
#define BK_EXPORT_BYTES 6144u
uint exportValue(uint i,uint tx,uint ty,uint w,uint h) {
    uint value=0;
    if(i<1024) {
        uint x=tx+(i%16)*4,y=min(h-1,ty+i/16);
        for(uint j=0;j<4;j++)value|=(BK_EXPORT_READ(y*w+min(w-1,x+j))&255u)<<(j*8);
    } else {
        uint k=i-1024,x=tx+(k%16)*4,y=min(h-1,ty+(k/16)*2);
        for(uint j=0;j<2;j++)value|=((BK_EXPORT_READ(y*w+min(w-1,x+j*2))>>8)&65535u)<<(j*16);
    }
    return value;
}
#else
#define BK_EXPORT_BYTES 16384u
uint exportValue(uint i,uint tx,uint ty,uint w,uint h) {
    return BK_EXPORT_READ(min(h-1,ty+i/64)*w+min(w-1,tx+i%64))|0xff000000u;
}
#endif

[numthreads(64,1,1)]
void exportTiles(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    // ANYKVM_FRAME_EXPORT
}

[numthreads(64,1,1)]
void exportPlanarTiles(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    // ANYKVM_PLANAR_EXPORT
}

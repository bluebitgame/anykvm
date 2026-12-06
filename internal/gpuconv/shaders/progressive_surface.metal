// Shared source sampling for BGRA RemoteFX and generic CPU preprocessing.
// BK_FRAME_NV12 belongs only to preprocessing and CPU export pipelines.
// BGRA geometry uses normalized mirror/zero-border sampling; direct reads stay exact.
// GPU RGB/YUV sampling and equality remain floating; chroma stays co-sited.
#include <metal_stdlib>
using namespace metal;
#if defined(BK_FRAME_NV12) && defined(BK_STANDARD_SOURCE)
#error RemoteFX source transforms require BGRA
#endif
#ifdef BK_FRAME_NV12
#define BK_SURFACE_ACCESS access::read
#else
#define BK_SURFACE_ACCESS access::sample
#endif
#ifndef BK_SAMPLE_DIRECT
#define BK_SAMPLE_DIRECT 0
#endif
#ifndef BK_SAMPLE_BORDERS
#define BK_SAMPLE_BORDERS 1
#endif
#ifndef BK_RETAINED_SOURCE
#define BK_RETAINED_SOURCE 0
#endif
#define directSource BK_SAMPLE_DIRECT
#define retainedSource BK_RETAINED_SOURCE
struct SurfaceSampler {
    texture2d<float, BK_SURFACE_ACCESS> texture;
    constant uint *p;
    sampler filtering;
    constant float4 *matrix;
#ifdef BK_FRAME_NV12
    texture2d<float, BK_SURFACE_ACCESS> chroma;
#endif
#ifndef BK_FRAME_NV12
    float3 linearRGB(uint x,uint y) {
#if BK_SAMPLE_BORDERS
        // Zero-border filtering can blend edge texels into upscaled letterboxes.
        // Keep exact black outside the fit; full-picture variants omit this test.
        if(x<p[6]||y<p[7]||x>=p[6]+p[8]||y>=p[7]+p[9])return float3(0);
#endif
        float4 row0=matrix[0],row1=matrix[1];
        float2 point=float2(x,y)+0.5f;
        float2 source=fma(float2(row0.x,row1.x),point.xx,
            fma(float2(row0.y,row1.y),point.yy,float2(row0.z,row1.z)));
        return texture.sample(filtering,source,level(0.0f)).rgb;
    }
#endif
#ifdef BK_FRAME_NV12
    float3 rawFloatNV(uint2 position) {return float3(texture.read(position).r,chroma.read(position/2).rg);}
    float3 fittedFloatNV(uint x,uint y) {
        if(x<p[6]||y<p[7]||x>=p[6]+p[8]||y>=p[7]+p[9])return float3(16.0f,128.0f,128.0f)/255.0f;
        bool swap=p[3]==90||p[3]==270;float2 rotated=swap?float2(p[1],p[0]):float2(p[0],p[1]);
        float2 position=(float2(x-p[6],y-p[7])+0.5f)*select(rotated/float2(p[8],p[9]),float2(1),rotated==float2(p[8],p[9]));
        float2 source=position;
        if(p[3]==90)source=float2(position.y,float(p[1])-position.x);
        else if(p[3]==180)source=float2(p[0],p[1])-position;
        else if(p[3]==270)source=float2(float(p[0])-position.y,position.x);
        source=clamp(source-0.5f,float2(0),float2(p[0]-1,p[1]-1));
        uint2 lo=uint2(floor(source)),hi=min(lo+1,uint2(p[0]-1,p[1]-1));float2 weight=fract(source);
        return mix(mix(rawFloatNV(lo),rawFloatNV(uint2(hi.x,lo.y)),weight.x),mix(rawFloatNV(uint2(lo.x,hi.y)),rawFloatNV(hi),weight.x),weight.y);
    }
#endif
    float3 floatPixel(uint x,uint y) {
#ifdef BK_FRAME_NV12
        float3 value=fittedFloatNV(x,y);value.yz=fittedFloatNV(x&~1u,y&~1u).yz;return value;
#else
#if BK_SAMPLE_DIRECT
        return texture.read(uint2(x,y)).rgb;
#else
        return linearRGB(x,y);
#endif
#endif
    }
    float3 comparePixel(uint x,uint y) { return floatPixel(x,y); }

};

// Floating ICT follows the Windows matrix. Values remain in natural YCbCr
// units; CS stages retain float arithmetic without the old integer x32 scale.
float3 floatColorFromTexture(float3 rgb) {
    float3 value=rgb.g*float3(0.587f,-0.331665f,-0.418531f);
    value=fma(rgb.r,float3(0.299f,-0.168935f,0.499813f),value);
    value=fma(rgb.b,float3(0.114f,0.50059f,-0.081282f),value);
    value.x=fma(value.x,255.0f,-128.0f);value.yz*=255.0f;return value;
}
#if !defined(BK_FRAME_NV12) && defined(BK_STANDARD_SOURCE)
float3 floatICTAt(thread SurfaceSampler &sampler,uint2 position) {
    position=min(position,uint2(sampler.p[4]-1,sampler.p[5]-1));
    return floatColorFromTexture(sampler.floatPixel(position.x,position.y));
}
// Shared source front end: keep source ICT and the first vertical pass
// in registers. Only completed low/high values enter the narrow CS workspace.
void floatVerticalPrepare(thread SurfaceSampler &sampler,threadgroup int *workspace,uint2 origin,uint lane) {
    threadgroup half *planes=reinterpret_cast<threadgroup half *>(workspace);
    uint column=lane%64,stripe=lane/64,begin=stripe*32/6,end=(stripe+1)*32/6;
    float3 even=floatICTAt(sampler,origin+uint2(column,begin*2)),leftEven=0,leftOdd=0;
    if(stripe){leftEven=floatICTAt(sampler,origin+uint2(column,begin*2-2));leftOdd=floatICTAt(sampler,origin+uint2(column,begin*2-1));}
    for(uint y=begin;y<end;y++) {
        float3 odd=floatICTAt(sampler,origin+uint2(column,2*y+1));
        float3 right=y==31?even:floatICTAt(sampler,origin+uint2(column,2*y+2));
        if(!y){leftEven=right;leftOdd=odd;}
        float3 high,low;firstVerticalPair(even,odd,leftEven,leftOdd,right,y,BK_PROGRESSIVE_REDUCE && sourceFirst,low,high);
        uint i=(2*y)*64+column;
        planes[i]=half(low.x);planes[4096+i]=half(low.y);planes[8192+i]=half(low.z);
        i+=64;planes[i]=half(high.x);planes[4096+i]=half(high.y);planes[8192+i]=half(high.z);
        leftEven=even;leftOdd=odd;even=right;
    }
}
#endif

// Compare sampled RGB directly. Integer packing is confined to wire/CPU exports.
#define BK_COMPARE_COLOR_TYPE float3
#define BK_COMPARE_COLOR_ZERO float3(0)
#define BK_COMPARE_DIFFERENT(a,b) any((a)!=(b))
uint comparisonWireColor(float3 color) {
#ifdef BK_FRAME_NV12
    return pack_float_to_unorm4x8(float4(color,1));
#else
    return pack_float_to_unorm4x8(float4(color.bgr,1));
#endif
}
#define BK_COMPARE_PACK_COLOR(value) comparisonWireColor(value)
float3 comparisonHistory(device const uint *pixels,uint index) {return float3(reinterpret_cast<device const packed_float3 *>(pixels)[index]);}
void comparisonStore(device uint *pixels,uint index,float3 color) {reinterpret_cast<device packed_float3 *>(pixels)[index]=packed_float3(color);}
// Metal supplies address spaces and atomics; the pixel loop is shared with HLSL.
#define BK_COMPARE_THREADS 64
#define BK_COMPARE_WIDTH p[4]
#define BK_COMPARE_HEIGHT p[5]
#define BK_COMPARE_FORCE p[10]
#define BK_COMPARE_PIXEL(x,y) sampler.comparePixel(x,y)
#define BK_COMPARE_PREVIOUS(offset,i) comparisonHistory(previous,sx==0xffffffff?offset/4:(sy+i/64)*p[4]+sx+i%64)
#define BK_COMPARE_STORE(offset,pixel) comparisonStore(current,offset/4,pixel)
#define BK_COMPARE_CLEAR(value) atomic_store_explicit(&groupDirty,value,memory_order_relaxed)
#define BK_COMPARE_OR(value) atomic_fetch_or_explicit(&groupDirty,value,memory_order_relaxed)
#define BK_COMPARE_LOAD atomic_load_explicit(&groupDirty,memory_order_relaxed)
#define BK_COMPARE_BARRIER() threadgroup_barrier(mem_flags::mem_threadgroup)
#define BK_COMPARE_SOLID 0
#define BK_COMPARE_NON_GRAY(pixel) false
#define ANYKVM_COMPARE_STATE uint
#define ANYKVM_COMPARE_BEGIN(state,lane) state=0
#define ANYKVM_COMPARE_SAMPLE(state,x,y,pixel)
#define ANYKVM_COMPARE_END(state,group,lane,dirty)

kernel void progressiveSurface(texture2d<float, BK_SURFACE_ACCESS> texture [[texture(0)]],
#ifdef BK_FRAME_NV12
    texture2d<float, BK_SURFACE_ACCESS> chroma [[texture(1)]],
#endif
    sampler filtering [[sampler(0)]],constant float4 *matrix [[buffer(8)]],constant uint *p [[buffer(0)]], device uint *current [[buffer(1)]],
    device const uint *previous [[buffer(2)]], device uint *flags [[buffer(3)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]]) {
    threadgroup atomic_uint groupDirty;
    threadgroup float3 groupColor;
    uint columns=(p[4]+63)/64,tile=group.y*columns+group.x;
 if((p[11]&2)!=0 && !p[10]){tile=p[13+((p[11]&1)?columns*((p[5]+63)/64)*2:0)+group.x];group.x=tile%columns;group.y=tile/columns;}
    uint sx=(p[11]&1)?p[12+tile*2]:0xffffffff,sy=(p[11]&1)?p[13+tile*2]:0;
    SurfaceSampler sampler{texture,p,filtering,matrix
#ifdef BK_FRAME_NV12
        ,chroma
#endif
    };
    if((p[11]&32)!=0 && p[10]==0){
        uint base=12+((p[11]&1)!=0?columns*((p[5]+63)/64)*2:0);bool dirty=false;
        for(uint i=0;i<p[base];i++){uint r=base+1+i*4;dirty=dirty||(group.x*64<p[r+2]&&group.y*64<p[r+3]&&group.x*64+64>p[r]&&group.y*64+64>p[r+1]);}
        if(!dirty){if(lane==0)flags[tile]=0;return;}
    }
    if((p[11]&4)!=0 && p[10]==0 && sx!=0xffffffffu){
        for(uint i=lane;i<4096;i+=64){uint x=group.x*64+i%64,y=group.y*64+i/64;if(x<p[4]&&y<p[5])comparisonStore(current,y*p[4]+x,sampler.comparePixel(x,y));}
        if(lane==0)flags[tile]=0;return;
    }
    // ANYKVM_COMPARE_BODY
    if(lane==0)flags[tile]=comparison;
}

#undef BK_COMPARE_NON_GRAY
#if defined(BK_FRAME_NV12) || !BK_FRAME_GRAYSCALE
#define BK_COMPARE_NON_GRAY(pixel) false
#define BK_FRAME_FIRST_AUX(comparison) 0u
#define BK_FRAME_NONFILL_COLOR(value) comparisonWireColor(value)
#else
#define BK_COMPARE_NON_GRAY(pixel) any((pixel).rg!=(pixel).gb)
#define BK_FRAME_FIRST_AUX(comparison) (((comparison)&4u)==0?0x04000000u:0u)
#define BK_FRAME_NONFILL_COLOR(value) 0u
#endif

#define BK_FRAME_CONSTANT constant
#define BK_FRAME_PLAN plan
#define BK_FRAME_QUALITY(i) quality[i]
#define BK_FRAME_HAS_MOVES ((p[11]&1)!=0)
#define BK_FRAME_TRUSTED(i) ((p[11]&4)!=0 && p[10]==0 && p[12+(i)*2]!=0xffffffffu)
#define BK_FRAME_SOURCE_X(i) p[12+(i)*2]
#define BK_FRAME_SOURCE_Y(i) p[13+(i)*2]
#define BK_FRAME_META(i) m[i]
#define BK_FRAME_META_STORE(i,value) m[i]=value
#define BK_FRAME_HAS_DAMAGE ((p[11]&2)!=0)
#define BK_FRAME_DAMAGE_TILE(i) p[13+((p[11]&1)?(((p[4]+63)/64)*((p[5]+63)/64)*2):0)+(i)]
#define BK_FRAME_DIRTY_PARAMS ,constant uint *p
#define BK_FRAME_DIRTY_ARGS ,p
#define BK_FRAME_RECT_DAMAGE ((p[11]&32)!=0)
#define BK_FRAME_RECT_WORD(i) p[12+((p[11]&1)!=0?((p[4]+63)/64)*((p[5]+63)/64)*2:0)+(i)]
// ANYKVM_FRAME_POLICY
// Queue-resident planning. Capture comparison snapshots each tile's eligibility
// before any FIRST/UPGRADE changes quality, so one capture cannot grant two stages.
#ifdef BK_RETAINED_COMPARE
#undef BK_COMPARE_PREVIOUS
#define BK_COMPARE_PREVIOUS(offset,i) (retainedSource?previousTexture.read(sx==0xffffffff?uint2(x,y):uint2(sx+i%64,sy+i/64)).rgb:comparisonHistory(previous,sx==0xffffffff?offset/4:(sy+i/64)*p[4]+sx+i%64))
#undef BK_COMPARE_STORE
#define BK_COMPARE_STORE(offset,pixel) if(!retainedSource)comparisonStore(current,offset/4,pixel)
#undef ANYKVM_COMPARE_SAMPLE
// Retained sources need neither pixel stores nor ICT during comparison. Once
// a lane knows the tile changed and is not solid, its remaining comparisons
// cannot change either vote. Materialized paths still visit every pixel.
#define ANYKVM_COMPARE_SAMPLE(state,x,y,pixel) if(retainedSource) { if((force || (changed&1)) && (changed&2) && (!BK_FRAME_GRAYSCALE || (changed&4)))break; }
kernel void progressiveSurfaceFrame(texture2d<float, BK_SURFACE_ACCESS> texture [[texture(0)]],
    texture2d<float,access::read> previousTexture [[texture(1)]],
    sampler filtering [[sampler(0)]],constant float4 *matrix [[buffer(8)]],constant uint *p [[buffer(0)]], device uint *current [[buffer(1)]],
    device const uint *previous [[buffer(2)]],device uint *plan [[buffer(3)]],
    device const uint *quality [[buffer(4)]],
    uint3 group [[threadgroup_position_in_grid]],uint lane [[thread_index_in_threadgroup]]) {
    threadgroup atomic_uint groupDirty;
    threadgroup float3 groupColor;
    SurfaceSampler sampler{texture,p,filtering,matrix};
    #undef BK_COMPARE_SOLID
    #define BK_COMPARE_SOLID 1
    uint first=p[2]>>16,budget=p[2]&65535;
    // ANYKVM_FRAME_ANALYZE
}
#else
kernel void progressiveSurfaceFrame(texture2d<float, BK_SURFACE_ACCESS> texture [[texture(0)]],
#ifdef BK_FRAME_NV12
    texture2d<float, BK_SURFACE_ACCESS> chroma [[texture(1)]],
#endif
    sampler filtering [[sampler(0)]],constant float4 *matrix [[buffer(8)]],constant uint *p [[buffer(0)]], device uint *current [[buffer(1)]],
    device const uint *previous [[buffer(2)]], device uint *plan [[buffer(3)]],
    device const uint *quality [[buffer(4)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]]) {
    threadgroup atomic_uint groupDirty;
    threadgroup float3 groupColor;
    SurfaceSampler sampler{texture,p,filtering,matrix
#ifdef BK_FRAME_NV12
        ,chroma
#endif
    };
    #undef BK_COMPARE_SOLID
    #define BK_COMPARE_SOLID 1
    uint first=p[2]>>16,budget=p[2]&65535;
    // ANYKVM_FRAME_ANALYZE
}
#endif
#ifdef BK_STANDARD_SOURCE
// FIRST uses independent component groups. SIMPLE shares RGB first-vertical
// work, then runs three 128-thread DWT partitions in parallel. Both source
// policies lease the capture texture through the codec command.
float3 sourceFloatRGB(thread SurfaceSampler &sampler,constant uint *metadata,uint tile,uint i) {
    uint width=metadata[6]/4,columns=(width+63)/64,index=metadata[8+tile];
    uint x=min(index%columns*64+i%64,width-1),y=min(index/columns*64+i/64,metadata[7]-1);
    return sampler.floatPixel(x,y);
}
float sourceComponent(thread SurfaceSampler &sampler,constant uint *metadata,uint tile,uint component,uint i) {
    float3 rgb=sourceFloatRGB(sampler,metadata,tile,i);
    float3 weights=component==0?float3(0.299f,0.587f,0.114f):component==1?float3(-0.168935f,-0.331665f,0.50059f):float3(0.499813f,-0.418531f,-0.081282f);
    float value=fma(rgb.b,weights.z,fma(rgb.r,weights.x,rgb.g*weights.y));
    return fma(value,255.0f,component==0?-128.0f:0.0f);
}
float3 sourceTriple(thread SurfaceSampler &sampler,constant uint *metadata,uint tile,uint i) {
    return floatColorFromTexture(sourceFloatRGB(sampler,metadata,tile,i));
}
void storeTriple(threadgroup half *dst,uint i,float3 value) {
    dst[i]=half(value.x);dst[4096+i]=half(value.y);dst[8192+i]=half(value.z);
}
kernel void progressiveSourceTransform(texture2d<float,access::sample> texture [[texture(0)]],
    device const uint *pixels [[buffer(0)]],constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]],device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]],device uint *output [[buffer(5)]],constant uint *parameters [[buffer(7)]],sampler filtering [[sampler(0)]],constant float4 *matrix [[buffer(8)]],
    uint3 group [[threadgroup_position_in_grid]],uint lane [[thread_index_in_threadgroup]]) {
    if(sourceFirst) {
        // Keep the 8 KiB component workspace and direct vertical lifting.
        if(group.x>=metadata[0])return;
        threadgroup int workspace[2048];
        SurfaceSampler sampler{texture,parameters,filtering,matrix};
        Progressive encoder{pixels,metadata,coefficients,segments,info,output,workspace,nullptr,nullptr};
        uint column=lane%64,stripe=lane/64;
        float even=sourceComponent(sampler,metadata,group.x,group.y,stripe*32*64+column),leftEven=0,leftOdd=0;
        if(stripe){leftEven=sourceComponent(sampler,metadata,group.x,group.y,30*64+column);leftOdd=sourceComponent(sampler,metadata,group.x,group.y,31*64+column);}
        for(uint y=stripe*16;y<(stripe+1)*16;y++) {
            float odd=sourceComponent(sampler,metadata,group.x,group.y,(2*y+1)*64+column);
            float right=y==31?even:sourceComponent(sampler,metadata,group.x,group.y,(2*y+2)*64+column);
            if(!y){leftEven=right;leftOdd=odd;}
            float high,low;firstVerticalPair(even,odd,leftEven,leftOdd,right,y,BK_PROGRESSIVE_REDUCE && sourceFirst,low,high);
            encoder.storeA(64,2*y*64+column,low);encoder.storeA(64,(2*y+1)*64+column,high);
            leftEven=even;leftOdd=odd;even=right;
        }
        if(metadata[0]>=128 || (metadata[1]&2))encoder.transform<true,false,true>(group,lane);
        else encoder.transform<false,false,true>(group,lane);
    } else {
        // Prepare all channels directly in registers, without a raw ICT plane.
        if(group.x>=metadata[0])return;
        threadgroup int workspace[6144];
        SurfaceSampler sampler{texture,parameters,filtering,matrix};
        uint width=metadata[6]/4,columns=(width+63)/64,index=metadata[8+group.x];
        floatVerticalPrepare(sampler,workspace,uint2(index%columns*64,index/columns*64),lane);
        group.y=lane/128;uint local=lane%128;
        Progressive encoder{pixels,metadata,coefficients,segments,info,output,workspace+group.y*2048,nullptr,nullptr};
        if(metadata[0]>=128 || (metadata[1]&2))encoder.transform<true,false,true>(group,local);
        else encoder.transform<false,false,true>(group,local);

    }
}

#endif
// Explicit quiet-period work uses the latest committed GPU image; it does not
// claim a new capture. The host admits at most one such job per quiet interval.
kernel void progressiveIdlePlan(device uint *plan [[buffer(0)]],device const uint *quality [[buffer(1)]],
    constant uint2 &options [[buffer(2)]],constant uint *p [[buffer(3)]],uint i [[thread_position_in_grid]]) {
    uint n=options.x,budget=options.y;
    // ANYKVM_FRAME_IDLE
}
// One workgroup collects all three stable candidate lists for this frame.
#define BK_FRAME_QUEUE_META(phase,i) ((phase)==0?m[i]:(phase)==1?m75[i]:m100[i])
#define BK_FRAME_QUEUE_STORE(phase,i,value) BK_FRAME_QUEUE_META(phase,i)=value
#define BK_FRAME_QUEUE_BARRIER threadgroup_barrier(mem_flags::mem_threadgroup|mem_flags::mem_device)
#define BK_FRAME_SIMPLE_SHARED 1
#define BK_FRAME_FIX_ENTROPY(phase,count,limit,args)
kernel void progressiveSelect(device uint *plan [[buffer(0)]],device uint *quality [[buffer(1)]],
    device uint *m [[buffer(2)]],device uint *m75 [[buffer(3)]],device uint *m100 [[buffer(4)]],uint lane [[thread_index_in_threadgroup]]) {
    threadgroup uint queueCounts[256];
    // ANYKVM_FRAME_COLLECT
}

uint frameExportRead(device const uint *pixels,texture2d<float,access::read> texture,uint index,uint width) {
#if BK_RETAINED_SOURCE
    return pack_float_to_unorm4x8(float4(texture.read(uint2(index%width,index/width)).bgr,1));
#else
    return comparisonWireColor(comparisonHistory(pixels,index));
#endif
}
#ifdef BK_EXPORT_PLANAR
// ANYKVM_PLANAR_COLOR
#else
struct FrameExporter {
    device const uint *pixels;
    texture2d<float,access::read> texture;
    uint width;
    #define BK_EXPORT_READ(i) frameExportRead(pixels,texture,i,width)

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

};
#endif
#undef BK_EXPORT_READ
#define BK_EXPORT_READ(i) frameExportRead(pixels,texture,i,p[4])
#define BK_EXPORT_META(i) metadata[i]
#define BK_EXPORT_WIDTH p[4]
#define BK_EXPORT_HEIGHT p[5]
#define BK_EXPORT_INFO(i,v) info[i]=v
#define BK_EXPORT_PIXEL(i,v) output[i]=v
// ANYKVM_ICT8_COLOR
kernel void frameExportICT8(texture2d<float,access::read> texture [[texture(0)]],constant uint *p [[buffer(0)]],device const uint *metadata [[buffer(1)]],
    device const uint *pixels [[buffer(2)]],device uint *info [[buffer(3)]],device uint *output [[buffer(4)]],
    uint3 group [[threadgroup_position_in_grid]],uint lane [[thread_index_in_threadgroup]]) {
    // ANYKVM_ICT8_EXPORT
}
kernel void frameExport(texture2d<float,access::read> texture [[texture(0)]],sampler filtering [[sampler(0)]],constant uint *p [[buffer(0)]],device const uint *metadata [[buffer(1)]],
    device const uint *pixels [[buffer(2)]],device uint *info [[buffer(3)]],device uint *output [[buffer(4)]],
    uint3 group [[threadgroup_position_in_grid]],uint lane [[thread_index_in_threadgroup]]) {
#ifdef BK_EXPORT_PLANAR
    // ANYKVM_PLANAR_EXPORT
#else
    FrameExporter exporter{pixels,texture,p[4]};
    #define exportValue(i,tx,ty,w,h) exporter.exportValue(i,tx,ty,w,h)
    // ANYKVM_FRAME_EXPORT
#endif
}

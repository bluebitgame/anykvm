// Floating Metal transforms with the shared RemoteFX integer entropy/cache pipeline.
#include <metal_stdlib>
using namespace metal;
#ifndef BK_COEFFICIENT_TILED
#define BK_COEFFICIENT_TILED 1
#endif
#ifndef BK_PROGRESSIVE_REDUCE
#define BK_PROGRESSIVE_REDUCE 0
#endif

// Metadata word 1 flags: dense entropy layout=2.
// Metadata words: tile count, input flags, quant, quality stage (or legacy omitted bits), pass (SIMPLE/FIRST/UPGRADE),
// cache tile count, resident BGRA row bytes/height, then one cache index per tile.
constant uint PROGRESSIVE_FIRST_LL = BK_PROGRESSIVE_REDUCE?4015:4032;
constant uint SEGMENT_BYTES = 32768;
constant uint MAX_SEGMENTS = 48;
// Each pipeline is compiled from a macro preamble. No function constants or
// runtime stage/quality selectors remain in coefficient loops.
#ifndef BK_STAGE_PASS
#define BK_STAGE_PASS 0
#endif
#ifndef BK_QUALITY_STAGE
#define BK_QUALITY_STAGE 0
#endif
#ifndef BK_ENTROPY_WIDE
#define BK_ENTROPY_WIDE 0
#endif
#ifndef BK_ENTROPY_COMPACT
#define BK_ENTROPY_COMPACT 0
#endif
#ifndef BK_TRANSFORM_INPUT
#define BK_TRANSFORM_INPUT 0
#endif
#ifndef BK_FIRST
#define BK_FIRST 0
#endif
#define entropyPass BK_STAGE_PASS
#define entropyWide BK_ENTROPY_WIDE
#define entropyCompact BK_ENTROPY_COMPACT
#define transformInput BK_TRANSFORM_INPUT
#define sourceFirst BK_FIRST
constant uint SOURCE_VERTICAL_INPUT=9;

// Shared first-vertical arithmetic. Mode and FIRST macros eliminate reduced
// edge handling from SIMPLE pipelines.
template<typename T>
[[clang::always_inline]] void firstVerticalPair(T even,T odd,T leftEven,T leftOdd,T right,uint y,bool reduced,thread T &low,thread T &high) {
    high=0.5f*fma(-0.5f,even+right,odd);
    low=fma(-0.125f,leftEven+right,fma(0.25f,leftOdd+odd,0.75f*even));
    if(reduced && y==31) {
        low=fma(-0.125f,leftEven,fma(0.25f,leftOdd,0.875f*even));
        high=fma(2.0f,odd,-even); // Extra low at row 32 replaces omitted high 31.
    }
}
struct Progressive {
    device const uint *pixels;
    constant uint *metadata;
    device int *coefficients;
    device uint *segments;
    device uint *info;
    device uint *output;
    threadgroup int *a;
    threadgroup int *b;
    threadgroup short *prepared;
    bool wide() {return entropyWide;}
    uint parameter(uint i) { return metadata[i]; }
uint coefficientBase(uint tile,uint component) {return BK_COEFFICIENT_TILED?((tile/4)*12288+component*4096)*4+(tile%4)*8:tile*12288+component*4096;}
uint coefficientOffset(uint i) {return BK_COEFFICIENT_TILED?(i/8)*32+i%8:i;}
uint segmentSlots() {return max(48u,parameter(0)*6);}
uint entropyBytes() {return entropyPass==2 && BK_QUALITY_STAGE>=0x100?4096:32768;}
uint rawBytes() {return entropyPass==2?2048:0;}
uint segmentCapacity(uint segment) {return (segment&1)!=0?rawBytes():entropyBytes();}
uint segmentOffset(uint segment) {return (segment/2)*(entropyBytes()+rawBytes())+((segment&1)!=0?entropyBytes():0);}
// Dense FIRST/SIMPLE writers run across tiles of one component. Interleave
// their dwords so nearby lanes no longer store 32 KiB apart. Pack reverses
// this mapping; wire bytes and the retained UPGRADE coefficient cache agree
// with the original layout. UPGRADE retains its entropy/raw segment layout.
uint outputWord(uint address) {
    if(entropyPass==2 || (parameter(0)<128 && !(parameter(1)&2))) return address/4;
    uint stream=address/32768,word=address%32768/4;
    return word*(parameter(0)*3)+(stream%3)*parameter(0)+stream/3;
}
// Prepared int16 values share the retained coefficient words (see below).
// Only the 32-coefficient nonzero bitmaps need transient workspace after the
// wire segments. Adjacent entropy streams read adjacent masks.
uint eventOffset(uint tile,uint component,uint block) {
    uint end=segmentSlots()/2*(entropyBytes()+rawBytes())/4;
    return end+(component*128+block)*parameter(0)+tile;
}

uint nextNonzero(uint tile,uint component,uint i) {
    while(i<4096) {
        uint mask=segments[eventOffset(tile,component,i/32)] & (0xffffffffu<<(i&31));
        if(mask) return (i&~31u)+ctz(mask);
        i=(i&~31u)+32;
    }
    return 4096;
}
[[clang::always_inline]] uint qualityBit(uint stage,uint component,uint i) {
    // Fold the fixed quality profile into contiguous coefficient ranges.
    // Unsigned subtraction tests a half-open range with one comparison.
#if BK_PROGRESSIVE_REDUCE
    const uint hl1End=1023,hh1Begin=2046,midBegin=3007,hl2End=3279,midEnd=3807,llBegin=4015;
#else
    const uint hl1End=1024,hh1Begin=2048,midBegin=3072,hl2End=3328,midEnd=3840,llBegin=4032;
#endif
    if(stage==0x100) {
        uint middle=uint(i-midBegin<midEnd-midBegin);
        uint crHigh=uint(component==2)*uint(i-hh1Begin<midBegin-hh1Begin);
        return 1+middle-crHigh;
    }
    if(stage==0x101) {
        uint lower=uint(i-midBegin<llBegin-midBegin);
        uint chromaMiddle=uint(component!=0)*uint(i-midBegin<hl2End-midBegin);
        uint crHigh=uint(component==2)*uint(i<hl1End);
        return lower+chromaMiddle+crHigh;
    }
    return 0;
}
uint byteAt(uint i) { return (pixels[i / 4] >> ((i & 3) * 8)) & 255; }
// Preserve the 8 KiB workspace: half for the first vertical plane, float for later LL.
float loadA(int size,int i) {return size==64?float(reinterpret_cast<threadgroup half *>(a)[i]):reinterpret_cast<threadgroup float *>(a)[i];}
void storeA(int size,int i,float v) {if(size==64) reinterpret_cast<threadgroup half *>(a)[i]=half(v);else reinterpret_cast<threadgroup float *>(a)[i]=v;}
int prepareValue(uint component,uint i,int v) {
    if(transformInput==SOURCE_VERTICAL_INPUT) {
        if(!sourceFirst)return v;
        uint n=qualityBit(0x100,component,i);
        return i>=PROGRESSIVE_FIRST_LL?v>>n:(v<0?-((-v)>>n):v>>n);
    }
    if(entropyPass==1) {
        if(BK_QUALITY_STAGE>=0x100) {
            uint n=qualityBit(BK_QUALITY_STAGE,component,i);
            v=i>=PROGRESSIVE_FIRST_LL?v>>n:(v<0?-((-v)>>n):v>>n);
        } else if(i<PROGRESSIVE_FIRST_LL) {uint n=BK_QUALITY_STAGE;v=v<0?-((-v)>>n):v>>n;}
    }
    return v;
}
// Low half: full quantized coefficient retained for UPGRADE. High half:
// FIRST/SIMPLE entropy input, including quality truncation and LL differences.
// ICT is bounded by +/-128. Reduced extrapolation has absolute weight sum 3
// on each first-level axis; later low passes have sum 1.5. The conservative
// bound is 128*3^2*1.5^4 = 5832. Quant >= 6 keeps the int16 cache exact.
int coefficient(uint index) {
    return int(reinterpret_cast<device const short *>(coefficients)[index*2]);
}
// One aligned write emits both values while they are still in registers.
// This replaces separate int32 cache and strided int16 preparation writes.
template<bool Dense>
void storeCoefficient(uint base,uint i,int v,uint tile,uint component,uint firstBits=0,bool ll=false) {
    uint word=uint(v)&65535u;
    if(Dense) {
        int prepared;
        // Specialized FIRST knows its subband at each store. Avoid classifying every
        // coefficient again; LL uses arithmetic shift, other bands truncate.
        if(transformInput==SOURCE_VERTICAL_INPUT)prepared=!sourceFirst?v:ll?v>>firstBits:(v<0?-((-v)>>firstBits):v>>firstBits);
        else prepared=prepareValue(component,i,v);
        word|=uint(prepared)<<16;
    }
    coefficients[base+coefficientOffset(i)]=int(word);
}
// Five-tap reduced boundaries: 64 -> 33/31, then 33 -> 17/16 and 17 -> 9/8.
// Preserve the interleaved CS workspace, including the extra low in the last row.
template<int Size,bool Vertical>
float2 reducedPair(uint line,uint i) {
    const uint hi=Size==64?31:Size/2;
    uint even=min(2*i,uint(Size-1)),leftEven=i?2*i-2:2,leftOdd=i?2*i-1:1;
    float e=loadA(Size,Vertical?even*Size+line:line*Size+even);
    float le=loadA(Size,Vertical?leftEven*Size+line:line*Size+leftEven);
    float lo=loadA(Size,Vertical?leftOdd*Size+line:line*Size+leftOdd);
    if(Size==64 && i==32)return float2(fma(2.0f,e,-le),0);
    if(Size==64 && i==31)return float2(fma(-0.125f,le,fma(0.25f,lo,0.875f*e)),0);
    if(Size!=64 && i==hi)return float2(fma(-0.25f,le,fma(0.5f,lo,0.75f*e)),0);
    uint odd=2*i+1,right=2*i+2;
    float o=loadA(Size,Vertical?odd*Size+line:line*Size+odd);
    float r=loadA(Size,Vertical?right*Size+line:line*Size+right);
    return float2(fma(-0.125f,le+r,fma(0.25f,lo+o,0.75f*e)),0.5f*fma(-0.5f,e+r,o));
}

template<int Size,bool Dense,bool Rolling=false,bool VerticalReady=false,bool Reduced=false>
[[clang::always_inline]] void transformLevel(uint base,uint lane,uint tile,uint component,bool,uint offset,float scale,bool last) {
    const int size=Size,hi=Reduced && Size==64?31:Size/2,lo=Reduced?(Size==64?33:(Size+1)/2):Size/2;
    const int hl=hi*lo,lh=lo*hi,hh=hi*hi;
    if((!VerticalReady && transformInput!=2 && transformInput!=SOURCE_VERTICAL_INPUT) || size!=64) {
        float lowValues[(Size*lo+127)/128],highValues[(Size*lo+127)/128];
        for(int i=int(lane);i<size*lo;i+=128) {
            int x=i%size,y=i/size;
            if(Reduced) {
                float2 value=reducedPair<Size,true>(x,y);lowValues[i/128]=value.x;highValues[i/128]=value.y;
            } else {
                float even=loadA(size,2*y*size+x),odd=loadA(size,(2*y+1)*size+x);
                float right=loadA(size,min(2*y+2,size-2)*size+x);
                float leftEven=loadA(size,(y?2*y-2:2)*size+x),leftOdd=loadA(size,(y?2*y-1:1)*size+x);
                highValues[i/128]=0.5f*fma(-0.5f,even+right,odd);
                lowValues[i/128]=fma(-0.125f,leftEven+right,fma(0.25f,leftOdd+odd,0.75f*even));
            }
        }
        threadgroup_barrier(mem_flags::mem_threadgroup);
        for(int i=int(lane);i<size*lo;i+=128) {
            int x=i%size,y=i/size;
            storeA(size,min(2*y,size-1)*size+x,lowValues[i/128]);
            if(y<hi)storeA(size,(2*y+1)*size+x,highValues[i/128]);
        }
        threadgroup_barrier(mem_flags::mem_threadgroup);
    }
    // Paired subbands and register-held LL remain shared by both macro variants.
    float lows[(lo*lo+127)/128];
    for(int i=int(lane);i<size*lo;i+=128) {
        int x=i%lo,y=i/lo,row=y<lo?min(2*y,size-1):2*(y-lo)+1;
        float low,high;
        if(Reduced) {float2 value=reducedPair<Size,false>(row,x);low=value.x;high=value.y;}
        else {
            float even=loadA(size,row*size+2*x),odd=loadA(size,row*size+2*x+1);
            float right=loadA(size,row*size+min(2*x+2,size-2));
            float leftEven=loadA(size,row*size+(x?2*x-2:2)),leftOdd=loadA(size,row*size+(x?2*x-1:1));
            high=0.5f*fma(-0.5f,even+right,odd);
            low=fma(-0.125f,leftEven+right,fma(0.25f,leftOdd+odd,0.75f*even));
        }
        if(x<hi) {
            int position=y<lo?y*hi+x:hl+lh+(y-lo)*hi+x;
            storeCoefficient<Dense>(base,offset+position,int(rint(high*scale)),tile,component,size==64 && component==2 && y>=lo?0:(size==32 || size==33)?2:1);
        }
        if(y>=lo)storeCoefficient<Dense>(base,offset+hl+(y-lo)*lo+x,int(rint(low*scale)),tile,component,(size==32 || size==33)?2:1);
        else lows[i/128]=low;
    }
    if(!last)threadgroup_barrier(mem_flags::mem_threadgroup);
    for(int i=int(lane);i<lo*lo;i+=128) {
        float value=lows[i/128];
        if(last)storeCoefficient<Dense>(base,offset+hl+lh+hh+i,int(rint(value*scale)),tile,component,1,true);
        else reinterpret_cast<threadgroup float *>(a)[i]=value;
    }
    if(!last)threadgroup_barrier(mem_flags::mem_threadgroup);
}

float inputValue(uint tile,uint component,uint i) {
    uint tileStart=tile*16384;
    float r,g,blue;
    {
        uint address=tileStart+i*4;
        if (transformInput==2) {
            uint width=parameter(6)/4,columns=(width+63)/64,index=parameter(8+tile);
            uint x=min(index%columns*64+i%64,width-1);
            uint y=min(index/columns*64+i/64,parameter(7)-1);
            float3 rgb=float3(reinterpret_cast<device const packed_float3 *>(pixels)[y*width+x]);
            float3 weights=component==0?float3(0.299f,0.587f,0.114f):component==1?float3(-0.168935f,-0.331665f,0.50059f):float3(0.499813f,-0.418531f,-0.081282f);
            return fma(fma(rgb.b,weights.z,fma(rgb.r,weights.x,rgb.g*weights.y)),255.0f,component==0?-128.0f:0.0f);
        }
        uint p=pixels[address / 4];
        blue=p&255; g=(p>>8)&255; r=(p>>16)&255;
    }
    float3 weights=component==0?float3(0.299f,0.587f,0.114f):component==1?float3(-0.168935f,-0.331665f,0.50059f):float3(0.499813f,-0.418531f,-0.081282f);
    float value=fma(float(blue),weights.z,fma(float(r),weights.x,float(g)*weights.y));
    return value-(component==0?128.0f:0.0f);
}

// Fuse resident pixel loading/ICT with first vertical lifting. Each lane
// owns one column in a 32-row stripe; a two-row halo keeps stripes independent.
// Only completed low/high pairs enter the shared plane. No SIMD-width contract.
void transformVerticalFirst(uint tile,uint component,uint lane,bool reduced) {
    uint column=lane%64,stripe=lane/64;
    float even=inputValue(tile,component,stripe*32*64+column),leftEven=0,leftOdd=0;
    if(stripe){leftEven=inputValue(tile,component,30*64+column);leftOdd=inputValue(tile,component,31*64+column);}
    for(uint y=stripe*16;y<(stripe+1)*16;y++) {
        float odd=inputValue(tile,component,(2*y+1)*64+column),right=y==31?even:inputValue(tile,component,(2*y+2)*64+column);
        if(!y){leftEven=right;leftOdd=odd;}
        float high,low;firstVerticalPair(even,odd,leftEven,leftOdd,right,y,reduced,low,high);
        storeA(64,2*y*64+column,low);storeA(64,(2*y+1)*64+column,high);
        leftEven=even;leftOdd=odd;even=right;
    }
}


uint preparedMask(uint base,uint lane) {
    uint mask=0;
    for(uint j=0;j<16;j++) {
        uint i=lane*32+j*2;
        mask|=uint((uint(coefficients[base+coefficientOffset(i)])>>16)!=0)<<(j*2);
        mask|=uint((uint(coefficients[base+coefficientOffset(i+1)])>>16)!=0)<<(j*2+1);
    }
    return mask;
}

template<bool Dense,bool Rolling=false,bool VerticalReady=false>
void transform(uint3 group, uint lane) {
    if ((transformInput<5 || transformInput==SOURCE_VERTICAL_INPUT) && entropyPass == 2) return;
    uint tile=group.x, component=group.y;
    uint cacheTile=entropyPass==0?tile:parameter(8+tile);
    uint base=coefficientBase(cacheTile,component);
    bool reduced=BK_PROGRESSIVE_REDUCE && sourceFirst;
    if(!VerticalReady) {
        if(transformInput==2)transformVerticalFirst(tile,component,lane,reduced);
        else if(transformInput<4)for(uint i=lane;i<4096;i+=128)storeA(64,i,inputValue(tile,component,i));
    }
    threadgroup_barrier(mem_flags::mem_threadgroup);
    // Fixed shapes let the compiler specialize division and edge branches.
    float scale=exp2(6.0f-float(parameter(2)));
    if(BK_PROGRESSIVE_REDUCE && sourceFirst) {
        transformLevel<64,Dense,Rolling,VerticalReady,true>(base,lane,tile,component,true,0,scale,false);
        transformLevel<33,Dense,Rolling,VerticalReady,true>(base,lane,tile,component,true,3007,scale,false);
        transformLevel<17,Dense,Rolling,VerticalReady,true>(base,lane,tile,component,true,3807,scale,true);
    } else {
    transformLevel<64,Dense,Rolling,VerticalReady>(base,lane,tile,component,false,0,scale,false);
    transformLevel<32,Dense,Rolling,VerticalReady>(base,lane,tile,component,false,3072,scale,false);
    transformLevel<16,Dense,Rolling,VerticalReady>(base,lane,tile,component,false,3840,scale,true);
    }
    if(Dense) {
        // Only LL differencing needs neighboring coefficients. Finish all
        // packed stores before readers access their retained low halves.
        threadgroup_barrier(mem_flags::mem_device);
        uint firstLL=sourceFirst?PROGRESSIVE_FIRST_LL:4032u;
        for(uint i=firstLL+lane;i<4096;i+=128) {
            int value=prepareValue(component,i,coefficient(base+coefficientOffset(i)));
            if(i>firstLL)value-=prepareValue(component,i-1,coefficient(base+coefficientOffset(i-1)));
            // Write only the prepared half; neighbors concurrently read the
            // retained half for differencing. No whole-word read/modify/write.
            reinterpret_cast<device short *>(coefficients)[(base+coefficientOffset(i))*2+1]=short(value);
        }
        // LL differencing must be visible too. Each lane owns one bitmap;
        // no atomics, extra kernel, or CPU/GPU synchronization is needed.
        threadgroup_barrier(mem_flags::mem_device);
        segments[eventOffset(tile,component,lane)]=preparedMask(base,lane);
    }
}

// One writer owns a dword-aligned segment. Finish zero-pads its last dword;
// segment lengths exclude padding. Overflow is signaled before any OOB store.
struct Writer { uint start; uint bits; uint word; uint capacity; uint stride; };
uint networkWord(uint v) {
    return (v>>24)|((v>>8)&0xff00)|((v<<8)&0xff0000)|(v<<24);
}
Writer writer(uint segment) {
    Writer w; w.start=segmentOffset(segment); w.bits=0; w.word=0; w.capacity=segmentCapacity(segment);
    // Hoist the interleave mapping out of the per-dword write loop.
    w.stride=entropyPass!=2 && (parameter(0)>=128 || (parameter(1)&2))?parameter(0)*3:1;
    w.start=outputWord(w.start);return w;
}
void writeBits(thread Writer &w,uint value,uint count) {
    if (count==0) return;
    // Each append contains at most 32 bits and crosses at most one word.
    value&=0xffffffffu>>(32-count);
    uint remaining=32-(w.bits&31);
    w.bits+=count;
    if (count<remaining) {
        w.word|=value<<(remaining-count);
        return;
    }
    uint carry=count-remaining;
    uint word=w.word|(value>>carry);
    uint offset=(w.bits/32-1)*4;
    if (offset<w.capacity) segments[w.start+(offset/4)*w.stride]=networkWord(word);
    w.word=carry!=0?value<<(32-carry):0;
}
void finish(Writer w,uint segment) {
    uint bytes=(w.bits+7)/8;
    if ((w.bits&31)!=0 && bytes<=segmentCapacity(segment)) segments[w.start+(w.bits/32)*w.stride]=networkWord(w.word);
    info[segment]=bytes;
}
int entropyValue(uint base,uint i) {
    int v=coefficient(base+coefficientOffset(i));
    if (entropyPass==1) {
        if(BK_QUALITY_STAGE>=0x100) {
            uint n=qualityBit(BK_QUALITY_STAGE,(base/(BK_COEFFICIENT_TILED?16384:4096))%3,i);
            v=i>=PROGRESSIVE_FIRST_LL?v>>n:(v<0?-((-v)>>n):v>>n);
        } else if(i<PROGRESSIVE_FIRST_LL) {uint n=BK_QUALITY_STAGE;v=v<0?-((-v)>>n):v>>n;}
    }
    return v;
}
// Official upgrades iterate a compact, ordered domain of changing subbands.
// Inactive coefficients are absent; they must not become eligible SRL zeros.
#if !BK_PROGRESSIVE_REDUCE
uint upgradeCount(uint component) {
    uint stage=BK_QUALITY_STAGE;
    if(stage==0x101)return component==0?3904u:component==1?3648u:1600u;
    if(stage==0x102)return component==2?1984u:960u;
    return 4096;
}
uint3 upgradeLocation(uint component,uint ordinal) {
    uint stage=BK_QUALITY_STAGE,i=ordinal;
    if(stage==0x101) {
        if(component==0)i+=ordinal<3840?0:192;
        else if(component==1)i+=ordinal<3072?0:ordinal<3584?256:448;
        else i+=ordinal<1024?1024:ordinal<1536?2304:2496;
        uint from=i>=3072 && i<3840?2:1;
        return uint3(i,from,from-1);
    }
    if(component!=2 || ordinal>=1024)i+=component==2?2048:3072;
    uint from=component!=0 && i>=3072 && i<3328?2:1;
    return uint3(i,from,0);
}
#else
uint upgradeCount(uint component) {
    uint stage=BK_QUALITY_STAGE;
    if(stage==0x101)return component==0?3888u:component==1?3616u:1632u;
    if(stage==0x102)return component==2?2031u:1008u;
    return 4096;
}
uint3 upgradeLocation(uint component,uint ordinal) {
    uint stage=BK_QUALITY_STAGE,i=ordinal;
    if(stage==0x101) {
        if(component==0)i+=ordinal<3807?0:208;
        else if(component==1)i+=ordinal<3007?0:ordinal<3535?272:480;
        else i+=ordinal<1023?1023:ordinal<1551?2256:2464;
        uint from=i>=3007 && i<3807?2:1;
        return uint3(i,from,from-1);
    }
    if(component!=2 || ordinal>=1023)i+=component==2?1984:3007;
    uint from=component!=0 && i>=3007 && i<3279?2:1;
    return uint3(i,from,0);
}
#endif
uint upgradeTag(uint base,uint ordinal) {
    uint component=(base/(BK_COEFFICIENT_TILED?16384:4096))%3,i=ordinal,bits=BK_QUALITY_STAGE,from=0,to=0;
    bool official=bits>=0x100;
    if(official) {uint3 location=upgradeLocation(component,ordinal);i=location.x;from=location.y;to=location.z;bits=from-to;}
    else if(i>=PROGRESSIVE_FIRST_LL)return 0;
    int v=coefficient(base+coefficientOffset(i));uint magnitude=abs(v),raw=0;
    if(official) {
        if(i>=PROGRESSIVE_FIRST_LL){raw=32;magnitude=uint(v>>to);}
        else{raw=(magnitude>>from)!=0?32:0;magnitude>>=to;}
    }else raw=magnitude>((1u<<bits)-1)?32:0;
    return (bits<<8)|raw|(v<0?16:0)|(magnitude&((1u<<bits)-1));
}
// Each lane owns an independent component stream. Adaptive state stays serial
// within that stream, while every SIMD lane does useful entropy work.
// Prepare independent work cooperatively. The adaptive RLGR/SRL writer is
// serial by definition, but must not serialize device-memory reads and quality
// table evaluation for all 4096 coefficients as well.
void prepareEntropy(uint3 group,uint lane) {
    uint component=group.y;
    uint base=coefficientBase(entropyPass==0?group.x:parameter(8+group.x),component);
    uint limit=entropyPass==2?upgradeCount(component):4096;
    for(uint i=lane;i<limit;i+=64) {
        if(entropyPass!=2) {
            int v=entropyValue(base,i);
            if(i>(entropyPass==1?PROGRESSIVE_FIRST_LL:4032u)) v-=entropyValue(base,i-1);
            prepared[i]=v;
            continue;
        }
        prepared[i]=int(upgradeTag(base,i));
    }
}
// Each thread scans one contiguous 64-coefficient block. The low 13 bits
// locate its next RLGR nonzero / SRL event; seven bits count eligible SRL
// zeros to the block end. The first entry also carries that block's raw bits.
void prepareEvents(uint3 group,uint lane) {
    bool upgrade=entropyPass==2;
    uint next=4096,zeros=0,rawBits=0;
    uint end=min((lane+1)*64,upgrade?upgradeCount(group.y):4096u);
    b[lane*64]=4096;
    for(int j=int(end)-1;j>=int(lane*64);j--) {
        uint i=uint(j),tag=uint(prepared[i]);
        if(upgrade) {
            if((tag>>8)!=0 && (tag&32)==0) {
                if((tag&15)!=0) next=i; else zeros++;
            }
            if((tag&32)!=0) rawBits+=tag>>8;
        } else if(prepared[i]!=0) next=i; else zeros++;
        b[i]=int(next|(zeros<<13));
    }
    b[lane*64]|=int(rawBits<<20);
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if(!upgrade) return;
    uint prefix=0;
    for(uint j=0;j<lane;j++) prefix+=uint(b[j*64])>>20;
    uint segment=group.x*6+group.y*2+1;
    device atomic_uint *raw=reinterpret_cast<device atomic_uint *>(segments+segmentOffset(segment)/4);
    // At most four raw bits per coefficient. Clear only the bounded 2 KiB
    // raw region; atomic OR lets adjacent chunks share an output dword safely.
    for(uint i=lane;i<512;i+=64) atomic_store_explicit(raw+i,0,memory_order_relaxed);
    threadgroup_barrier(mem_flags::mem_device | mem_flags::mem_threadgroup);
    for(uint i=lane*64;i<end;i++) {
        uint tag=uint(prepared[i]);
        if((tag&32)==0) continue;
        uint count=tag>>8,value=tag&15,word=prefix/32,remaining=32-(prefix&31);
        if(count<=remaining)
            atomic_fetch_or_explicit(raw+word,networkWord(value<<(remaining-count)),memory_order_relaxed);
        else {
            uint carry=count-remaining;
            atomic_fetch_or_explicit(raw+word,networkWord(value>>carry),memory_order_relaxed);
            atomic_fetch_or_explicit(raw+word+1,networkWord(value<<(32-carry)),memory_order_relaxed);
        }
        prefix+=count;
    }
    if(lane==63) info[segment]=(prefix+7)/8;
}
// Compact records contain cumulative eligible zeros and an 11-bit SRL tag.
uint splitOffset(uint tile,uint c,uint i) { return segmentSlots()/2*(entropyBytes()+rawBytes())/4+(tile*3+c)*4098+i; }
uint splitEvent(uint tile,uint c,uint i) {return segments[splitOffset(tile,c,i)];}
uint cachedNextEvent(uint i,thread uint &zeros,uint component) {
    while(i<upgradeCount(component)) {
        uint tag=uint(b[i]),next=tag&8191;
        zeros+=(tag>>13)&127;
        if(next!=4096) {zeros-=(uint(b[next])>>13)&127;return next;}
        i=(i/64+1)*64;
    }
    return 4096;
}
uint nextEvent(uint base,uint i,thread uint &zeros,thread Writer &raw) {
    uint limit=upgradeCount((base/(BK_COEFFICIENT_TILED?16384:4096))%3);
    for(;i<limit;i++) {
        uint tag=upgradeTag(base,i);
        if((tag>>8)==0) continue;
        if(tag&32) {writeBits(raw,tag&15,tag>>8);continue;}
        if(tag&15) return i;
        zeros++;
    }
    return 4096;
}
int deltaValue(uint component,uint i,uint tile) {
    if(!wide())return prepared[i];
    uint cacheTile=entropyPass==0?tile:parameter(8+tile);
    return coefficients[coefficientBase(cacheTile,component)+coefficientOffset(i)]>>16;
}

void golomb(thread Writer &w,uint value,thread int &krp) {
    uint kr=uint(krp>>3), quotient=value>>kr;
    uint count=quotient+1+kr;
    if (count<=32) {
        uint code=(0xffffffffu<<(kr+1))|(value&((1u<<kr)-1));
        writeBits(w,code,count);
    } else {
        uint unary=quotient;
        while (unary>=32) { writeBits(w,0xffffffffu,32); unary-=32; }
        if (unary!=0) writeBits(w,(1u<<unary)-1,unary);
        writeBits(w,0,1); writeBits(w,value,kr);
    }
    // Equivalent bounded update without separate quotient==0/>1 paths.
    krp=clamp(krp+(quotient==0?-2:quotient==1?0:int(quotient)),0,80);
}

void encodeFirst(thread Writer &w,uint c,uint tile) {
    int kp=8,krp=8;
        for (uint i=0;i<4096;i++) {
            int k=kp>>3,v=deltaValue(c,i,tile);
            uint code;
            if(k>0) {
                uint run=0;
                if(wide()) {
                    if(v==0) {
                        uint next=nextNonzero(tile,c,i+1);
                        run=next-i;i=next;
                        if(i<4096)v=deltaValue(c,i,tile);
                    }
                } else {
                    while(v==0) {
                        run++;i++;
                        if(i==4096)break;
                        v=deltaValue(c,i,tile);
                    }
                }
                while(run>=(1u<<k)) {writeBits(w,0,1);run-=1u<<k;kp=min(80,kp+4);k=kp>>3;}
                writeBits(w,1,1);writeBits(w,run,k);
                if(i==4096)break;
                writeBits(w,v<0?1:0,1);
                code=uint(abs(v)-1);kp=max(0,kp-6);
            } else {
                code=v<0?-v*2-1:v*2;
                kp=code==0?min(80,kp+3):max(0,kp-3);
            }
            // Rejoin run and direct modes before the variable-length writer.
            golomb(w,code,krp);
        }
}

void encodeTiles(uint3 group) {
    uint tile=group.x,c=group.y,segment=tile*6+c*2;
    uint base=coefficientBase(entropyPass==0?tile:parameter(8+tile),c);
    Writer w=writer(segment),raw=writer(segment+1);
    int kp=8,krp=8;
    if (entropyPass==2) {
        uint i=0,processedZeros=0;
        uint eventCount=entropyCompact?splitEvent(tile,c,0):4096;
        for (;;) {
            uint run=0;
            uint record=0;
            if(entropyCompact) {
                record=i<eventCount?splitEvent(tile,c,i+2):0;
                uint zeros=i<eventCount?record>>11:splitEvent(tile,c,1);
                run=zeros-processedZeros;processedZeros=zeros;
            } else i=wide()?nextEvent(base,i,run,raw):cachedNextEvent(i,run,c);
            if(i==eventCount && run==0) break;
            uint k=kp>>3;
            while(run>=(1u<<k)) {writeBits(w,0,1);run-=1u<<k;kp=min(80,kp+4);k=kp>>3;}
            writeBits(w,1,1);writeBits(w,run,k);kp=max(0,kp-6);
            if(i==eventCount) break;
            uint tag=entropyCompact?record&2047:wide()?upgradeTag(base,i):uint(prepared[i]),magnitude=tag&15,mask=(1u<<(tag>>8))-1;
            writeBits(w,(tag>>4)&1,1);writeBits(w,0,magnitude-1);
            if(magnitude<mask) writeBits(w,1,1);
            i++;
        }
        // Pad to a byte before adding the required SRL lookahead byte.
        if ((w.bits&7)!=0) writeBits(w,0,8-(w.bits&7));
        writeBits(w,0,8);
    } else {
        encodeFirst(w,c,tile);
    }
    finish(w,segment);
    if((wide() && !entropyCompact) || entropyPass!=2) finish(raw,segment+1);
}

void indexSegments(uint lane) {
    uint count=parameter(0)*6,chunk=(count+63)/64;
    uint start=min(lane*chunk,count),end=min(start+chunk,count),total=0,invalid=0;
    for(uint i=start;i<end;i++) {
        uint size=info[i];
        if(size>segmentCapacity(i)) invalid=1;
        info[segmentSlots()+16+i]=total;
        total+=(size+3)&~3u;
    }
    a[lane]=int(total);b[lane]=int(invalid);
    threadgroup_barrier(mem_flags::mem_threadgroup);
    uint prefix=0;
    for(uint j=0;j<lane;j++) prefix+=uint(a[j]);
    for(uint i=start;i<end;i++) info[segmentSlots()+16+i]+=prefix;
    if(lane==63) info[segmentSlots()]=prefix+total;
    if(lane==0) {
        for(uint j=0;j<64;j++) invalid|=uint(b[j]);
        info[segmentSlots()+1]=invalid;
    }
}

void packSegments(uint3 group,uint lane) {
    if (info[segmentSlots()+1]!=0) return;
    uint segment=group.x+group.y*1024;
    if(segment>=parameter(0)*6) return;
    for (uint i=lane*4;i<info[segment];i+=256)
        output[(info[segmentSlots()+16+segment]+i)/4]=segments[outputWord(segmentOffset(segment)+i)];
}

};
kernel void progressiveTransform(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]]) {
    threadgroup int a[2048];
    Progressive p{pixels,metadata,coefficients,segments,info,output,a,nullptr,nullptr};
    if(group.x>=metadata[0])return;
    if(metadata[0]>=128 || (metadata[1]&2))p.transform<true>(group,lane);
    else p.transform<false>(group,lane);
}

kernel void progressiveEntropy(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],

    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]],
    uint3 groupSize [[threads_per_threadgroup]]) {
    threadgroup short values[4096];
    threadgroup int events[4096];
    Progressive p{pixels,metadata,coefficients,segments,info,output,nullptr,events,values};
    if(entropyWide) {
        // GPU selection may compact a whole screen to only a few streams.
        // Spread those streams across groups instead of filling one group.
        group.x=(metadata[1]&2)!=0 && metadata[0]<128?
            group.x+lane*min(metadata[0],(metadata[5]+63)/64):group.x*groupSize.x+lane;
        if(group.x<metadata[0]) p.encodeTiles(group);
        return;
    }
    if(group.x>=metadata[0])return;
    p.prepareEntropy(group,lane);
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if(entropyPass==2) p.prepareEvents(group,lane);
    if(lane==0) p.encodeTiles(group);
}

kernel void progressiveUpgradePrepare(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]],
    uint3 groupSize [[threads_per_threadgroup]]) {
    threadgroup uint counts[64],zeroCounts[64],rawCounts[64];
    threadgroup short values[4096];
    Progressive p{pixels,metadata,coefficients,segments,info,output,nullptr,nullptr,values};
    if(group.x>=metadata[0])return;
    p.prepareEntropy(group,lane);
    threadgroup_barrier(mem_flags::mem_threadgroup);

    uint count=0,zeros=0,rawBits=0,end=min((lane+1)*64,p.upgradeCount(group.y));
    for(uint i=lane*64;i<end;i++) {
        uint tag=uint(ushort(values[i]));
        if(tag&32)rawBits+=tag>>8;
        if((tag>>8)!=0 && !(tag&32)) {if(tag&15)count++;else zeros++;}
    }
    counts[lane]=count;zeroCounts[lane]=zeros;rawCounts[lane]=rawBits;
    threadgroup_barrier(mem_flags::mem_threadgroup);
    uint prefix=0,zeroPrefix=0,rawPrefix=0;
    for(uint j=0;j<lane;j++){prefix+=counts[j];zeroPrefix+=zeroCounts[j];rawPrefix+=rawCounts[j];}
    if(lane==63){segments[p.splitOffset(group.x,group.y,0)]=prefix+count;segments[p.splitOffset(group.x,group.y,1)]=zeroPrefix+zeros;}
    uint segment=group.x*6+group.y*2+1;
    device atomic_uint *raw=reinterpret_cast<device atomic_uint *>(segments+p.segmentOffset(segment)/4);
    for(uint i=lane;i<512;i+=64)atomic_store_explicit(raw+i,0,memory_order_relaxed);
    threadgroup_barrier(mem_flags::mem_device);
    uint packed=0;
    for(uint i=lane*64;i<end;i++) {
        uint tag=uint(ushort(values[i]));
        if(tag&32){
            uint bits=tag>>8,value=tag&15,remaining=32-(rawPrefix&31);
            if(bits<remaining)packed|=value<<(remaining-bits);
            else {uint carry=bits-remaining;packed|=value>>carry;
                if(packed)atomic_fetch_or_explicit(raw+rawPrefix/32,p.networkWord(packed),memory_order_relaxed);
                packed=carry?value<<(32-carry):0;}
            rawPrefix+=bits;continue;
        }
        if((tag>>8)==0)continue;
        if(tag&15)segments[p.splitOffset(group.x,group.y,2+prefix++)]=(zeroPrefix<<11)|tag;
        else zeroPrefix++;
    }
    if(packed)atomic_fetch_or_explicit(raw+rawPrefix/32,p.networkWord(packed),memory_order_relaxed);
    if(lane==63)info[segment]=(rawPrefix+7)/8;
}

kernel void progressiveUpgradeEncode(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]],
    uint3 groupSize [[threads_per_threadgroup]]) {
    group.x=group.x*groupSize.x+lane;
    if(group.x>=metadata[0]) return;
    Progressive p{pixels,metadata,coefficients,segments,info,output,nullptr,nullptr,nullptr};
    p.encodeTiles(group);
}

kernel void progressiveIndex(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]]) {
    threadgroup int sums[128];
    Progressive p{pixels,metadata,coefficients,segments,info,output,sums,sums+64,nullptr};
    p.indexSegments(lane);
}
kernel void progressivePack(device const uint *pixels [[buffer(0)]], constant uint *metadata [[buffer(1)]],
    device int *coefficients [[buffer(2)]], device uint *segments [[buffer(3)]],
    device uint *info [[buffer(4)]], device uint *output [[buffer(5)]],
    uint3 group [[threadgroup_position_in_grid]], uint lane [[thread_index_in_threadgroup]]) {
    Progressive p{pixels,metadata,coefficients,segments,info,output,nullptr,nullptr,nullptr};
    p.packSegments(group,lane);
}

// Float ICT/five-tap DWT; quantized coefficients and entropy remain integer.
// Input contains dirty, edge-extended 64x64 BGRA tiles or resident float RGB.
// All coefficients, including FIRST's retained bits, remain on the GPU.
#ifdef __spirv__
#define BINDING(n) [[vk::binding(n, 0)]]
#else
#define BINDING(n)
#endif
#ifndef BK_COEFFICIENT_TILED
#define BK_COEFFICIENT_TILED 0
#endif
#ifndef BK_RESIDENT_FLOAT
#define BK_RESIDENT_FLOAT 0
#endif
BINDING(0) ByteAddressBuffer pixels : register(t0);
BINDING(1) ByteAddressBuffer metadata : register(t1);
BINDING(2) RWStructuredBuffer<int> coefficients : register(u0);
BINDING(3) RWStructuredBuffer<uint> segments : register(u1);
BINDING(4) RWStructuredBuffer<uint> info : register(u2);
BINDING(5) RWStructuredBuffer<uint> output : register(u3);

// Natural-range Float CS bounds retained coefficients by 5832 at quant >= 6.
// Fixed native variants reserve 16 KiB per component, including RLGR state
// overhead. Legacy test adapters retain their original segment layout.
#ifndef BK_FIRST_SEGMENT_BYTES
#define BK_FIRST_SEGMENT_BYTES 32768
#endif
// Metadata words: tile count, NV12, quant, quality stage (or legacy omitted bits), pass (SIMPLE/FIRST/UPGRADE),
// cache tile count, resident BGRA row bytes/height, then one coefficient-cache index per tile.
static const uint SEGMENT_BYTES = BK_FIRST_SEGMENT_BYTES;
static const uint MAX_SEGMENTS = 48;
// Vertical low/high pairs share one 32-bit word. Each column/stripe writer
// owns both halves; later LL levels reuse this same 8 KiB plane as int32.
// This keeps exact int16 storage on SM5 without native 16-bit arithmetic.
groupshared int a[2048];
static uint sharedOffset=0;
groupshared uint preparedWords[2048];
groupshared int sums[128];
groupshared uint counts[64],zeroCounts[64],rawCounts[64];
groupshared int b[4096];

uint parameter(uint i) {
    return metadata.Load(i*4);
}
#if defined(__spirv__) || defined(ANYKVM_SHADER_EMULATOR)
#define BK_BRANCH
#define BK_LOOP
#define BK_PASS_BRANCH
#else
#define BK_BRANCH [branch]
#define BK_LOOP [loop]
#ifdef BK_STAGE_PASS
#define BK_PASS_BRANCH
#else
#define BK_PASS_BRANCH [branch]
#endif
#endif
// Native pipelines define these fixed settings at compilation.
#ifndef BK_STAGE_PASS
#define BK_STAGE_PASS parameter(4)
#endif
#ifndef BK_QUALITY_STAGE
#define BK_QUALITY_STAGE parameter(3)
#endif
#ifndef BK_PROGRESSIVE_REDUCE
#define BK_PROGRESSIVE_REDUCE 1
#endif
#define PROGRESSIVE_FIRST_LL (BK_PROGRESSIVE_REDUCE ? 4015u : 4032u)
// Standard kernels group four tiles and eight adjacent coefficients. This
// retains coalesced DWT stores without duplicating the prepared high halves.
uint coefficientBase(uint tile,uint component) {return BK_COEFFICIENT_TILED?((tile/4)*12288+component*4096)*4+(tile%4)*8:tile*12288+component*4096;}
uint coefficientOffset(uint i) {return BK_COEFFICIENT_TILED?(i/8)*32+i%8:i;}
uint segmentSlots() {return max(48u,parameter(0)*6);}
uint entropyBytes() {return BK_STAGE_PASS==2 && BK_QUALITY_STAGE>=0x100?4096:BK_FIRST_SEGMENT_BYTES;}
uint rawBytes() {return BK_STAGE_PASS==2?2048:0;}
uint segmentCapacity(uint segment) {return (segment&1)!=0?rawBytes():entropyBytes();}
uint segmentOffset(uint segment) {return (segment/2)*(entropyBytes()+rawBytes())+((segment&1)!=0?entropyBytes():0);}
// Dense FIRST/SIMPLE writers run across tiles of one component. Interleave
// their dwords so nearby lanes no longer store 32 KiB apart. Pack reverses
// this mapping; wire bytes and the retained UPGRADE coefficient cache agree
// with the original layout. UPGRADE retains its entropy/raw segment layout.
uint outputWord(uint address) {
    if(BK_STAGE_PASS==2 || (parameter(0)<128 && !(parameter(1)&2))) return address/4;
    uint stream=address/BK_FIRST_SEGMENT_BYTES,word=address%BK_FIRST_SEGMENT_BYTES/4;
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
    uint found=4096;
    BK_LOOP while(i<4096 && found==4096) {
        uint mask=segments[eventOffset(tile,component,i/32)] & (0xffffffffu<<(i&31));
        if(mask) found=(i&~31u)+firstbitlow(mask);
        else i=(i&~31u)+32;
    }
    return found;
}
uint qualityBit(uint stage,uint component,uint i) {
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
uint byteAt(uint i) { return (pixels.Load(i & ~3u) >> ((i & 3) * 8)) & 255; }
// Pack first-level low/high pairs as half floats into the existing 8 KiB
// shared plane. Smaller LL planes use float32 in the same allocation.
float loadA(int size,int i) {
    if(size!=64)return asfloat(a[sharedOffset+i]);
    uint word=uint(a[sharedOffset+(i/128)*64+i%64]);
    return f16tof32((word>>((i/64%2)*16))&65535u);
}
int prepareValue(uint component,uint i,int v) {
    if(BK_STAGE_PASS==1) {
        if(BK_QUALITY_STAGE>=0x100) {
            uint n=qualityBit(BK_QUALITY_STAGE,component,i);
            v=i>=PROGRESSIVE_FIRST_LL?v>>n:(v<0?-((-v)>>n):v>>n);
        } else if(i<PROGRESSIVE_FIRST_LL) {uint n=BK_QUALITY_STAGE;v=v<0?-((-v)>>n):v>>n;}
    }
    return v;
}
// Low half: full quantized coefficient retained for UPGRADE. High half:
// FIRST/SIMPLE entropy input, including quality truncation and LL differences.
// Natural-range floating ICT/DWT is quantized once into retained int16.
// FIRST entropy input and LL differences use the independent high half.
int coefficient(uint index) {
    return int(uint(coefficients[index])<<16)>>16;
}
// One aligned write emits both values while they are still in registers.
// This replaces separate int32 cache and strided int16 preparation writes.
void storeCoefficient(bool Dense,uint base,uint i,int v,uint tile,uint component) {
    uint word=uint(v)&65535u;
    if(Dense)word|=uint(prepareValue(component,i,v))<<16;
    coefficients[base+coefficientOffset(i)]=int(word);
}
// Immutable five-point input reads allow paired low/high outputs without
// a separate high staging barrier. Preserve the CS interleaved LL workspace.
float2 waveletPair(int size,bool vertical,uint lineIndex,uint i,bool reduced) {
    uint hi=reduced && size==64?31:size/2;
    uint e=min(2*i,uint(size-1)),le=i?2*i-2:2,lo=i?2*i-1:1;
    float even=loadA(size,vertical?e*size+lineIndex:lineIndex*size+e);
    float leftEven=loadA(size,vertical?le*size+lineIndex:lineIndex*size+le);
    float leftOdd=loadA(size,vertical?lo*size+lineIndex:lineIndex*size+lo);
    if(reduced && size==64 && i==32)return float2(mad(2.0,even,-leftEven),0);
    if(reduced && size==64 && i==31)return float2(mad(-0.125,leftEven,mad(0.25,leftOdd,0.875*even)),0);
    if(reduced && size!=64 && i==hi)return float2(mad(-0.25,leftEven,mad(0.5,leftOdd,0.75*even)),0);
    uint o=2*i+1,r=reduced?2*i+2:min(2*i+2,uint(size-2));
    float odd=loadA(size,vertical?o*size+lineIndex:lineIndex*size+o);
    float right=loadA(size,vertical?r*size+lineIndex:lineIndex*size+r);
    return float2(mad(-0.125,leftEven+right,mad(0.25,leftOdd+odd,0.75*even)),0.5*mad(-0.5,even+right,odd));
}
void transformLevel(bool Dense,uint inputMode,uint base,uint lane,uint tile,uint component,int size,bool reduced,uint offset,float scale,bool last) {
    int hi=reduced && size==64?31:size/2,lo=reduced?(size==64?33:(size+1)/2):size/2;
    int hl=hi*lo,lh=lo*hi,hh=hi*hi;
    if(size!=64) {
        float lowValues[9],highValues[9];
        for(int vRead=int(lane);vRead<size*lo;vRead+=128) {
            float2 v=waveletPair(size,true,vRead%size,vRead/size,reduced);
            lowValues[vRead/128]=v.x;highValues[vRead/128]=v.y;
        }
        GroupMemoryBarrierWithGroupSync();
        for(int vWrite=int(lane);vWrite<size*lo;vWrite+=128) {
            int x=vWrite%size,y=vWrite/size;
            a[sharedOffset+min(2*y,size-1)*size+x]=asint(lowValues[vWrite/128]);
            if(y<hi)a[sharedOffset+(2*y+1)*size+x]=asint(highValues[vWrite/128]);
        }
        GroupMemoryBarrierWithGroupSync();
    }
    float lows[9];
    for(int hIndex=int(lane);hIndex<size*lo;hIndex+=128) {
        int x=hIndex%lo,y=hIndex/lo,row=y<lo?min(2*y,size-1):2*(y-lo)+1;
        float2 v=waveletPair(size,false,row,x,reduced);
        if(x<hi) {
            int position=y<lo?y*hi+x:hl+lh+(y-lo)*hi+x;
            storeCoefficient(Dense,base,offset+position,int(round(v.y*scale)),tile,component);
        }
        if(y>=lo)storeCoefficient(Dense,base,offset+hl+(y-lo)*lo+x,int(round(v.x*scale)),tile,component);
        else lows[hIndex/128]=v.x;
    }
    if(!last)GroupMemoryBarrierWithGroupSync();
    for(int lowIndex=int(lane);lowIndex<lo*lo;lowIndex+=128) {
        float v=lows[lowIndex/128];
        if(last)storeCoefficient(Dense,base,offset+hl+lh+hh+lowIndex,int(round(v*scale)),tile,component);
        else a[sharedOffset+lowIndex]=asint(v);
    }
    if(!last)GroupMemoryBarrierWithGroupSync();
}

float inputValue(uint inputMode,uint tile,uint component,uint i) {
    float3 rgb;
    if(inputMode==2) {
        uint width=parameter(6)/4,columns=(width+63)/64,index=parameter(8+tile);
        uint x=min(index%columns*64+i%64,width-1),y=min(index/columns*64+i/64,parameter(7)-1);
        #if BK_RESIDENT_FLOAT
        rgb=asfloat(pixels.Load3((y*width+x)*12))*255.0;
#else
        uint p=pixels.Load((y*width+x)*4);rgb=float3((p>>16)&255,(p>>8)&255,p&255);
#endif
    } else {
        uint p=pixels.Load(tile*16384+i*4);
        rgb=float3((p>>16)&255,(p>>8)&255,p&255);
    }
    float3 weights=component==0?float3(0.299,0.587,0.114):component==1?float3(-0.168935,-0.331665,0.50059):float3(0.499813,-0.418531,-0.081282);
    return mad(rgb.z,weights.z,mad(rgb.x,weights.x,rgb.y*weights.y))-(component==0?128.0:0.0);
}

// Fuse resident pixel loading/ICT with first vertical lifting. Each lane
// owns one column in a 32-row stripe; a two-row halo keeps stripes independent.
// Only completed low/high pairs enter the shared plane. No SIMD-width contract.
void transformVerticalFirst(uint inputMode,uint tile,uint component,uint lane,bool reduced) {
    uint column=lane%64,stripe=lane/64;
    float even=inputValue(inputMode,tile,component,stripe*32*64+column),leftEven=0,leftOdd=0;
    if(stripe){leftEven=inputValue(inputMode,tile,component,30*64+column);leftOdd=inputValue(inputMode,tile,component,31*64+column);}
    for(uint y=stripe*16;y<(stripe+1)*16;y++) {
        float odd=inputValue(inputMode,tile,component,(2*y+1)*64+column);
        float right=y==31?even:inputValue(inputMode,tile,component,(2*y+2)*64+column);
        if(!y){leftEven=right;leftOdd=odd;}
        float high=0.5*mad(-0.5,even+right,odd);
        float low=mad(-0.125,leftEven+right,mad(0.25,leftOdd+odd,0.75*even));
        if(reduced && y==31){low=mad(-0.125,leftEven,mad(0.25,leftOdd,0.875*even));high=mad(2.0,odd,-even);}
        a[sharedOffset+y*64+column]=int(f32tof16(low)|(f32tof16(high)<<16));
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

void transformInput(uint3 group, uint lane, uint inputMode) {
    if(group.x>=parameter(0))return;
    bool Dense=parameter(0)>=128 || (parameter(1)&2)!=0;
    if (BK_STAGE_PASS == 2) return;
    uint tile=group.x, component=group.y;
    uint cacheTile=(BK_STAGE_PASS==0)?tile:parameter(8+tile);
    uint base=coefficientBase(cacheTile,component);
    bool reduced=BK_PROGRESSIVE_REDUCE && BK_STAGE_PASS==1;
    transformVerticalFirst(inputMode,tile,component,lane,reduced);
    GroupMemoryBarrierWithGroupSync();
    // Fixed shapes let the compiler specialize division and edge branches.
    float shift=exp2(6.0-float(parameter(2)));
    if(reduced) {
        transformLevel(Dense,inputMode,base,lane,tile,component,64,true,0,shift,false);
        transformLevel(Dense,inputMode,base,lane,tile,component,33,true,3007,shift,false);
        transformLevel(Dense,inputMode,base,lane,tile,component,17,true,3807,shift,true);
    } else {
        transformLevel(Dense,inputMode,base,lane,tile,component,64,false,0,shift,false);
        transformLevel(Dense,inputMode,base,lane,tile,component,32,false,3072,shift,false);
        transformLevel(Dense,inputMode,base,lane,tile,component,16,false,3840,shift,true);
    }
    if(Dense) {
        // Only LL differencing needs neighboring coefficients. Finish all
        // packed stores before readers access their retained low halves.
        DeviceMemoryBarrierWithGroupSync();
        uint firstLL=BK_STAGE_PASS==1?PROGRESSIVE_FIRST_LL:4032u;
        for(uint i=firstLL+lane;i<4096;i+=128) {
            int value=prepareValue(component,i,coefficient(base+coefficientOffset(i)));
            if(i>firstLL)value-=prepareValue(component,i-1,coefficient(base+coefficientOffset(i-1)));
            // Write only the prepared half; neighbors concurrently read the
            // retained half for differencing. No whole-word read/modify/write.
            coefficients[base+coefficientOffset(i)]=int((uint(coefficients[base+coefficientOffset(i)])&65535u)|(uint(value)<<16));
        }
        // LL differencing must be visible too. Each lane owns one bitmap;
        // no atomics, extra kernel, or CPU/GPU synchronization is needed.
        DeviceMemoryBarrierWithGroupSync();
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
    Writer w={0,0,0,0,0};
    w.start=segmentOffset(segment); w.capacity=segmentCapacity(segment);
    // Hoist the interleave mapping out of the per-dword write loop.
    w.stride=BK_STAGE_PASS!=2 && (parameter(0)>=128 || (parameter(1)&2))?parameter(0)*3:1;
    w.start=outputWord(w.start);return w;
}
void writeBits(inout Writer w,uint value,uint count) {
    BK_BRANCH if (count!=0) {
        // Each append contains at most 32 bits and crosses at most one word.
        value&=0xffffffffu>>(32-count);
        uint remaining=32-(w.bits&31);
        w.bits+=count;
        BK_BRANCH if (count<remaining) {
            w.word|=value<<(remaining-count);
        } else {
            uint carry=count-remaining;
            uint word=w.word|(value>>carry);
            uint offset=(w.bits/32-1)*4;
            BK_BRANCH if (offset<w.capacity) segments[w.start+(offset/4)*w.stride]=networkWord(word);
            w.word=carry!=0?value<<(32-carry):0;
        }
    }
}
void finish(Writer w,uint segment) {
    uint bytes=(w.bits+7)/8;
    BK_BRANCH if ((w.bits&31)!=0 && bytes<=segmentCapacity(segment)) segments[w.start+(w.bits/32)*w.stride]=networkWord(w.word);
    info[segment]=bytes;
}
int entropyValue(uint base,uint i) {
    int v=coefficient(base+coefficientOffset(i));
    if (BK_STAGE_PASS==1) {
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
int preparedAt(uint i) {return int((preparedWords[i/2]>>((i&1)*16))<<16)>>16;}
int entropyPreparedValue(uint base,uint component,uint i) {
    if(BK_STAGE_PASS!=2) {
        int v=entropyValue(base,i);
        if(i>(BK_STAGE_PASS==1?PROGRESSIVE_FIRST_LL:4032u))v-=entropyValue(base,i-1);
        return v;
    }
    return int(upgradeTag(base,i));
}
void prepareEntropy(uint3 group,uint lane) {
    uint component=group.y,base=coefficientBase((BK_STAGE_PASS==0)?group.x:parameter(8+group.x),component);
    // Each lane owns a complete packed pair, avoiding half-word write races.
    uint limit=BK_STAGE_PASS==2?upgradeCount(component):4096;
    BK_LOOP for(uint pair=lane;pair<(limit+1)/2;pair+=64) {
        int low=entropyPreparedValue(base,component,pair*2),high=pair*2+1<limit?entropyPreparedValue(base,component,pair*2+1):0;
        preparedWords[pair]=(uint(low)&65535u)|(uint(high)<<16);
    }
}
// Each thread scans one contiguous 64-coefficient block. The low 13 bits
// locate its next RLGR nonzero / SRL event; seven bits count eligible SRL
// zeros to the block end. The first entry also carries that block's raw bits.
void prepareEvents(uint3 group,uint lane) {
    uint next=4096,zeros=0,rawBits=0;
    uint end=min((lane+1)*64,upgradeCount(group.y));
    b[lane*64]=4096;
    BK_LOOP for(int reverseIndex=int(end)-1;reverseIndex>=int(lane*64);reverseIndex--) {
        uint i=uint(reverseIndex),tag=uint(preparedAt(i));
        if((tag>>8)!=0 && (tag&32)==0) {
            if((tag&15)!=0) next=i; else zeros++;
        }
        if((tag&32)!=0) rawBits+=tag>>8;
        b[i]=int(next|(zeros<<13));
    }
    b[lane*64]|=int(rawBits<<20);
    GroupMemoryBarrierWithGroupSync();
    uint prefix=0;
    BK_LOOP for(uint prefixLane=0;prefixLane<lane;prefixLane++) prefix+=uint(b[prefixLane*64])>>20;
    uint segment=group.x*6+group.y*2+1;
    uint rawBase=segmentOffset(segment)/4;
    // At most four raw bits per coefficient. Clear only the bounded 2 KiB
    // raw region; atomic OR lets adjacent chunks share an output dword safely.
    BK_LOOP for(uint clearWord=lane;clearWord<512;clearWord+=64) segments[rawBase+clearWord]=0;
    DeviceMemoryBarrierWithGroupSync();
    BK_LOOP for(uint rawIndex=lane*64;rawIndex<end;rawIndex++) {
        uint tag=uint(preparedAt(rawIndex));
        BK_BRANCH if((tag&32)!=0) {
            uint count=tag>>8,value=tag&15,word=prefix/32,remaining=32-(prefix&31);
            BK_BRANCH if(count<=remaining)
                InterlockedOr(segments[rawBase+word],networkWord(value<<(remaining-count)));
            else {
                uint carry=count-remaining;
                InterlockedOr(segments[rawBase+word],networkWord(value>>carry));
                InterlockedOr(segments[rawBase+word+1],networkWord(value<<(32-carry)));
            }
            prefix+=count;
        }
    }
    BK_BRANCH if(lane==63) info[segment]=(prefix+7)/8;
}
// Compact records contain cumulative eligible zeros and an 11-bit SRL tag.
uint splitOffset(uint tile,uint c,uint i) { return segmentSlots()/2*(entropyBytes()+rawBytes())/4+(tile*3+c)*4098+i; }
uint splitEvent(uint tile,uint c,uint i) {return segments[splitOffset(tile,c,i)];}
uint cachedNextEvent(uint i,inout uint zeros,uint component) {
    uint found=4096;
    BK_LOOP while(i<upgradeCount(component) && found==4096) {
        uint tag=uint(b[i]),next=tag&8191;
        zeros+=(tag>>13)&127;
        if(next!=4096) {zeros-=(uint(b[next])>>13)&127;found=next;}
        else i=(i/64+1)*64;
    }
    return found;
}
uint nextEvent(uint base,uint i,inout uint zeros,inout Writer raw) {
    uint limit=upgradeCount((base/(BK_COEFFICIENT_TILED?16384:4096))%3);
    uint found=4096;
    BK_LOOP while(i<limit && found==4096) {
        uint tag=upgradeTag(base,i);
        BK_BRANCH if((tag>>8)!=0) {
            BK_BRANCH if(tag&32) {
                writeBits(raw,tag&15,tag>>8);
            } else {
                if(tag&15) found=i;
                else zeros++;
            }
        }
        i++;
    }
    return found;
}
int wideDeltaValue(uint component,uint i,uint tile) {
    uint cacheTile=BK_STAGE_PASS==0?tile:parameter(8+tile);
    return coefficients[coefficientBase(cacheTile,component)+coefficientOffset(i)]>>16;
}

void golomb(inout Writer w,uint value,inout int krp) {
    uint kr=uint(krp>>3), quotient=value>>kr;
    uint count=quotient+1+kr;
    BK_BRANCH if (count<=32) {
        uint code=(0xffffffffu<<(kr+1))|(value&((1u<<kr)-1));
        writeBits(w,code,count);
    } else {
        uint unary=quotient;
        BK_LOOP while (unary>=32) { writeBits(w,0xffffffffu,32); unary-=32; }
        BK_BRANCH if (unary!=0) writeBits(w,(1u<<unary)-1,unary);
        writeBits(w,0,1); writeBits(w,value,kr);
    }
    // Equivalent bounded update without separate quotient==0/>1 paths.
    krp=clamp(krp+(quotient==0?-2:quotient==1?0:int(quotient)),0,80);
}

// Specialize shared-memory and wide-memory writers at compile time so
// independent entry points never reference uninitialized groupshared arrays.
#define BK_DEFINE_ENCODE_FIRST(name, readValue, skipZeros) \
void name(inout Writer w,uint c,uint tile) { \
    int kp=8,krp=8; \
    BK_LOOP for (uint i=0;i<4096;i++) { \
        int k=kp>>3,v=(readValue); \
        uint code=0; \
        bool emit=true; \
        BK_BRANCH if(k>0) { \
            uint run=0; \
            skipZeros \
            BK_LOOP while(run>=(1u<<k)) {writeBits(w,0,1);run-=1u<<k;kp=min(80,kp+4);k=kp>>3;} \
            writeBits(w,1,1);writeBits(w,run,k); \
            BK_BRANCH if(i==4096) { \
                emit=false; \
            } else { \
                writeBits(w,v<0?1:0,1); \
                code=uint(abs(v)-1);kp=max(0,kp-6); \
            } \
        } else { \
            code=v<0?-v*2-1:v*2; \
            kp=code==0?min(80,kp+3):max(0,kp-3); \
        } \
        BK_BRANCH if(emit) golomb(w,code,krp); \
    } \
}

BK_DEFINE_ENCODE_FIRST(encodeFirstShared, preparedAt(i),
    BK_LOOP while(v==0 && i<4096) { run++;i++; if(i<4096)v=preparedAt(i); })
BK_DEFINE_ENCODE_FIRST(encodeFirstWide, wideDeltaValue(c,i,tile),
    if(v==0) { uint next=nextNonzero(tile,c,i+1); run=next-i;i=next; if(i<4096)v=wideDeltaValue(c,i,tile); })

#define BK_DEFINE_ENCODE_STREAM(name, eventCountExpr, nextStep, tagExpr, encodeFirstFn, finishRawStmt) \
void name(uint3 group) { \
    uint tile=group.x,c=group.y,segment=tile*6+c*2; \
    uint base=coefficientBase((BK_STAGE_PASS==0)?tile:parameter(8+tile),c); \
    Writer w=writer(segment),raw=writer(segment+1); \
    int kp=8; \
    BK_PASS_BRANCH if (BK_STAGE_PASS==2) { \
        uint eventIndex=0,processedZeros=0; \
        uint eventCount=(eventCountExpr); \
        bool running=true; \
        BK_LOOP while (running) { \
            uint run=0; \
            uint record=0; \
            nextStep \
            BK_BRANCH if(eventIndex==eventCount && run==0) { \
                running=false; \
            } else { \
                uint k=kp>>3; \
                BK_LOOP while(run>=(1u<<k)) {writeBits(w,0,1);run-=1u<<k;kp=min(80,kp+4);k=kp>>3;} \
                writeBits(w,1,1);writeBits(w,run,k);kp=max(0,kp-6); \
                BK_BRANCH if(eventIndex==eventCount) { \
                    running=false; \
                } else { \
                    uint tag=(tagExpr); \
                    uint magnitude=tag&15,mask=(1u<<(tag>>8))-1; \
                    writeBits(w,(tag>>4)&1,1);writeBits(w,0,magnitude-1); \
                    BK_BRANCH if(magnitude<mask) writeBits(w,1,1); \
                    eventIndex++; \
                } \
            } \
        } \
        BK_BRANCH if ((w.bits&7)!=0) writeBits(w,0,8-(w.bits&7)); \
        writeBits(w,0,8); \
    } else { \
        encodeFirstFn(w,c,tile); \
    } \
    finish(w,segment); \
    finishRawStmt \
}

BK_DEFINE_ENCODE_STREAM(encodeStreamShared, 4096u,
    eventIndex=cachedNextEvent(eventIndex,run,c);,
    uint(preparedAt(eventIndex)), encodeFirstShared,
    BK_PASS_BRANCH if(BK_STAGE_PASS!=2) finish(raw,segment+1);)
BK_DEFINE_ENCODE_STREAM(encodeStreamWide, 4096u,
    eventIndex=nextEvent(base,eventIndex,run,raw);,
    upgradeTag(base,eventIndex), encodeFirstWide,
    finish(raw,segment+1);)
BK_DEFINE_ENCODE_STREAM(encodeStreamCompact, splitEvent(tile,c,0),
    record=eventIndex<eventCount?splitEvent(tile,c,eventIndex+2):0;
    uint zeros=eventIndex<eventCount?record>>11:splitEvent(tile,c,1);
    run=zeros-processedZeros;processedZeros=zeros;,
    record&2047, encodeFirstWide,
    BK_PASS_BRANCH if(BK_STAGE_PASS!=2) finish(raw,segment+1);)

void indexStreams(uint lane) {
    uint count=parameter(0)*6,chunk=(count+63)/64;
    uint start=min(lane*chunk,count),end=min(start+chunk,count),total=0,invalid=0;
    BK_LOOP for(uint stream=start;stream<end;stream++) {
        uint size=info[stream];
        if(size>segmentCapacity(stream)) invalid=1;
        info[segmentSlots()+16+stream]=total;
        total+=(size+3)&~3u;
    }
    sums[lane]=int(total);sums[64+lane]=int(invalid);
    GroupMemoryBarrierWithGroupSync();
    uint prefix=0;
    BK_LOOP for(uint prefixLane=0;prefixLane<lane;prefixLane++) prefix+=uint(sums[prefixLane]);
    BK_LOOP for(uint offsetStream=start;offsetStream<end;offsetStream++) info[segmentSlots()+16+offsetStream]+=prefix;
    BK_BRANCH if(lane==63) info[segmentSlots()]=prefix+total;
    BK_BRANCH if(lane==0) {
        BK_LOOP for(uint statusLane=0;statusLane<64;statusLane++) invalid|=uint(sums[64+statusLane]);
        info[segmentSlots()+1]=invalid;
    }
}

void packStreams(uint3 group,uint lane) {
    BK_BRANCH if (info[segmentSlots()+1]==0) {
        uint segment=group.x+group.y*1024;
        BK_BRANCH if(segment<parameter(0)*6) {
            BK_LOOP for (uint i=lane*4;i<info[segment];i+=256)
                output[(info[segmentSlots()+16+segment]+i)/4]=segments[outputWord(segmentOffset(segment)+i)];
        }
    }
}

[numthreads(64,1,1)]
void prepareUpgrade(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    BK_BRANCH if(group.x<parameter(0)) {
        prepareEntropy(group,lane);
        GroupMemoryBarrierWithGroupSync();
        uint count=0,zeros=0,rawBits=0,end=min((lane+1)*64,upgradeCount(group.y));
        BK_LOOP for(uint scanIndex=lane*64;scanIndex<end;scanIndex++) {
            uint tag=uint(preparedAt(scanIndex));
            if(tag&32)rawBits+=tag>>8;
            if((tag>>8)!=0 && !(tag&32)) {if(tag&15)count++;else zeros++;}
        }
        counts[lane]=count;zeroCounts[lane]=zeros;rawCounts[lane]=rawBits;
        GroupMemoryBarrierWithGroupSync();
        uint prefix=0,zeroPrefix=0,rawPrefix=0;
        BK_LOOP for(uint j=0;j<lane;j++){prefix+=counts[j];zeroPrefix+=zeroCounts[j];rawPrefix+=rawCounts[j];}
        BK_BRANCH if(lane==63){segments[splitOffset(group.x,group.y,0)]=prefix+count;segments[splitOffset(group.x,group.y,1)]=zeroPrefix+zeros;}
        uint segment=group.x*6+group.y*2+1;
        uint rawBase=segmentOffset(segment)/4;
        BK_LOOP for(uint clearWord=lane;clearWord<512;clearWord+=64)segments[rawBase+clearWord]=0;
        DeviceMemoryBarrierWithGroupSync();
        uint packed=0;
        BK_LOOP for(uint eventIndex=lane*64;eventIndex<end;eventIndex++) {
            uint tag=uint(preparedAt(eventIndex));
            BK_BRANCH if(tag&32){
                uint bits=tag>>8,value=tag&15,remaining=32-(rawPrefix&31);
                BK_BRANCH if(bits<remaining)packed|=value<<(remaining-bits);
                else {uint carry=bits-remaining;packed|=value>>carry;
                    BK_BRANCH if(packed)InterlockedOr(segments[rawBase+rawPrefix/32],networkWord(packed));
                    packed=carry?value<<(32-carry):0;}
                rawPrefix+=bits;
            } else {
                BK_BRANCH if((tag>>8)!=0) {
                    BK_BRANCH if(tag&15)segments[splitOffset(group.x,group.y,2+prefix++)]=(zeroPrefix<<11)|tag;
                    else zeroPrefix++;
                }
            }
        }
        BK_BRANCH if(packed)InterlockedOr(segments[rawBase+rawPrefix/32],networkWord(packed));
        BK_BRANCH if(lane==63)info[segment]=(rawPrefix+7)/8;
    }
}

#ifndef BK_TRANSFORM_INPUT
#if defined(__spirv__) && !defined(ANYKVM_SHADER_EMULATOR)
[[vk::constant_id(0)]] const uint progressiveInputMode=0;
#define BK_TRANSFORM_INPUT progressiveInputMode
#else
#define BK_TRANSFORM_INPUT 0
#endif
#endif
[numthreads(128,1,1)]
void main(uint3 group : SV_GroupID, uint lane : SV_GroupIndex) {
#if defined(__spirv__) && !defined(ANYKVM_SHADER_EMULATOR)
    transformInput(group,lane,BK_TRANSFORM_INPUT);
#else
    transformInput(group,lane,0);
#endif
}
[numthreads(128,1,1)]
void mainResident(uint3 group : SV_GroupID, uint lane : SV_GroupIndex) {
    transformInput(group,lane,2);
}


[numthreads(64,1,1)]
void encodeTiles(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    BK_BRANCH if(group.x<parameter(0)) {
        prepareEntropy(group,lane);
        GroupMemoryBarrierWithGroupSync();
        BK_PASS_BRANCH if(BK_STAGE_PASS==2)prepareEvents(group,lane);
        BK_BRANCH if(lane==0)encodeStreamShared(group);
    }
}
[numthreads(64,1,1)]
void encodeIndependent(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    // Match the GPU-selected sparse grid on every backend.
    group.x=(parameter(1)&2)!=0 && parameter(0)<128?
        group.x+lane*min(parameter(0),(parameter(5)+63)/64):group.x*64+lane;
    BK_BRANCH if(group.x<parameter(0))encodeStreamWide(group);
}
[numthreads(1,1,1)]
void encodeIndependentSparse(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    BK_BRANCH if(group.x<parameter(0))encodeStreamWide(group);
}
[numthreads(64,1,1)]
void encodeUpgrade(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    group.x=group.x*64+lane;
    BK_BRANCH if(group.x<parameter(0))encodeStreamCompact(group);
}
[numthreads(1,1,1)]
void encodeUpgradeSparse(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {
    BK_BRANCH if(group.x<parameter(0))encodeStreamCompact(group);
}
[numthreads(64,1,1)]
void indexSegments(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {indexStreams(lane);}
[numthreads(64,1,1)]
void packSegments(uint3 group : SV_GroupID,uint lane : SV_GroupIndex) {packStreams(group,lane);}

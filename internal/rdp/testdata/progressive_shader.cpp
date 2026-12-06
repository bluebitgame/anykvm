// Execute shipped Float HLSL with scalar math and independent entropy checks
// on hosts without D3D11/Vulkan. This does not emulate a GPU driver.
#include <algorithm>
#include <cmath>
#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <iostream>
#include <mutex>
#include <stdexcept>
#include <thread>
#include <vector>
using uint=uint32_t;
using std::min; using std::max; using std::clamp;
struct int3;
struct uint3 { uint x,y,z; explicit uint3(int3 v); uint3(uint x,uint y,uint z):x(x),y(y),z(z) {} };
struct int3 {
    int x,y,z;
    int3(int x,int y,int z):x(x),y(y),z(z) {}
};
int3 operator+(int3 a,int3 b) {return int3(a.x+b.x,a.y+b.y,a.z+b.z);}
uint3::uint3(int3 v): x(v.x), y(v.y), z(v.z) {}
int3 operator+(int3 a,int n) {return int3(a.x+n,a.y+n,a.z+n);}
int3 operator>>(int3 a,int n) {return int3(a.x>>n,a.y>>n,a.z>>n);}
int3 clamp(int3 v,int3 lo,int3 hi) {
    return int3(std::clamp(v.x,lo.x,hi.x),std::clamp(v.y,lo.y,hi.y),std::clamp(v.z,lo.z,hi.z));
}
uint3 operator<<(uint3 v,uint n) {return uint3(v.x<<n,v.y<<n,v.z<<n);}
uint3 &operator|=(uint3 &a,uint3 b) {a.x|=b.x; a.y|=b.y; a.z|=b.z; return a;}
struct float2 {float x,y;float2(float x,float y):x(x),y(y){}};
struct float3 {float x,y,z;float3(float x=0,float y=0,float z=0):x(x),y(y),z(z){}};
uint asuint(float f){uint v;memcpy(&v,&f,4);return v;}
int asint(float f){return int(asuint(f));}
float asfloat(int v){float f;memcpy(&f,&v,4);return f;}
float mad(float a,float b,float c){return std::fma(a,b,c);}

#define round std::nearbyint
uint f32tof16(float f){_Float16 h=(_Float16)f;uint16_t v;memcpy(&v,&h,2);return v;}
float f16tof32(uint v){uint16_t b=v;_Float16 h;memcpy(&h,&b,2);return float(h);}
struct ByteBuffer {
    std::vector<uint> words;
    uint &operator[](size_t i) { return words.at(i); }
    uint Load(uint offset) { return words.at(offset/4); }
    void Store(uint offset,uint value) { words.at(offset/4)=value; }
    void InterlockedOr(uint offset,uint value) { __atomic_fetch_or(&words.at(offset/4),value,__ATOMIC_RELAXED); }
};
ByteBuffer pixels,metadata,segments,output;
std::vector<int> coefficients;
std::vector<uint> info(112);
class Barrier {
    std::mutex mutex;
    std::condition_variable changed;
    unsigned count=0,generation=0;
public:
    void wait(unsigned participants) {
        std::unique_lock<std::mutex> lock(mutex);
        unsigned old=generation;
        if (++count==participants) { count=0;generation++;changed.notify_all(); }
        else changed.wait(lock,[&]{return generation!=old;});
    }
} barrier;
thread_local unsigned groupSize=64;
void GroupMemoryBarrierWithGroupSync() { barrier.wait(groupSize); }
void DeviceMemoryBarrierWithGroupSync() { barrier.wait(groupSize); }
void AllMemoryBarrierWithGroupSync() { barrier.wait(groupSize); }
uint firstbitlow(uint value) {return __builtin_ctz(value);}
void InterlockedOr(uint &value,uint bits) {__atomic_fetch_or(&value,bits,__ATOMIC_RELAXED);}
void InterlockedOr(std::atomic<uint> &value,uint bits) { value.fetch_or(bits); }

ByteBuffer sourcePixels,surfaceParameters,currentPixels,previousPixels,selected75,selected100;
std::vector<uint> dirtyTiles,tileQuality;
#define __spirv__ 1
#define ANYKVM_SHADER_EMULATOR 1
#include "surface.hpp"

#include "shader.hpp"
#include "progressive_float_reference.h"
#include "../../gpuconv/progressive_layout.h"

template<typename F> void groups(uint count,uint width,F fn) {
 std::vector<std::thread> threads;
 for(uint lane=0;lane<width;lane++)threads.emplace_back([=]{groupSize=width;for(uint i=0;i<count;i++){fn(i,lane);barrier.wait(width);}});
 for(auto &t:threads)t.join();
}

// Compare the compact upgrade domain with the independent full quality-table
// traversal, including every boundary, omitted band, and component profile.
static void checkUpgradeDomains() {
    metadata.words.assign(16,0);
    for(uint stage=0x101;stage<=0x102;stage++)for(uint component=0;component<3;component++) {
        metadata.words[3]=stage;
        uint ordinal=0;
        for(uint i=0;i<4096;i++) {
            uint from=qualityBit(stage-1,component,i),to=qualityBit(stage,component,i);
            if(from==to)continue;
            uint3 location=upgradeLocation(component,ordinal++);
            if(location.x!=i || location.y!=from || location.z!=to)
                throw std::runtime_error("Compact UPGRADE domain differs from quality profiles");
        }
        if(ordinal!=upgradeCount(component))throw std::runtime_error("Compact UPGRADE count");
    }
}

int main() {
    try {
        checkUpgradeDomains();
        uint32_t full4K[8]={2040,0,6,0x100,1,2040,3840*4,2160};
        if(bk_progressive_float_work_bytes(full4K)>128u*1024*1024 || bk_progressive_float_scratch_bytes(full4K)>128u*1024*1024 || bk_progressive_work_bytes(full4K)<=128u*1024*1024)
            throw std::runtime_error("Float 4K storage-range admission regressed");
        for (;;) {
            metadata.words.resize(16);
            std::cin.read((char *)metadata.words.data(),64);
            if (std::cin.eof()) return 0;
            if (!std::cin) return 2;
            uint bytes; std::cin.read((char *)&bytes,4);
            pixels.words.resize(bytes/4); std::cin.read((char *)pixels.words.data(),bytes);
            if (!std::cin) return 3;
            if(metadata.words[15]==0x434f4546){
                uint size=uint(coefficients.size()*2),lengths[48]={};std::vector<int16_t> retained(coefficients.size());
                for(size_t i=0;i<retained.size();i++)retained[i]=int16_t(coefficients[i]);
                std::cout.write((char *)&size,4);std::cout.write((char *)lengths,sizeof(lengths));std::cout.write((char *)retained.data(),size);std::cout.flush();continue;
            }
            if(metadata.words[15]==0x504c4e52) {
                uint w=metadata.words[0],h=metadata.words[1],n=((w+63)/64)*((h+63)/64);
                previousPixels.words=pixels.words;surfaceParameters.words.assign(12,0);
                surfaceParameters.words[4]=w;surfaceParameters.words[5]=h;
                currentPixels.words.assign(std::max(16u,8+n),0);currentPixels.words[0]=n;
                for(uint i=0;i<n;i++)currentPixels.words[8+i]=n-1-i;
                dirtyTiles.assign(n*1536,0);tileQuality.assign(std::max(48u,n*6)+2,0);
                groups(n,64,[](uint i,uint lane){exportPlanarTiles({i,0,0},lane);});
                uint size=n*6144,lengths[48]={size};
                if(tileQuality[std::max(48u,n*6)]!=size)throw std::runtime_error("Planar export size");
                std::cout.write((char *)&size,4);std::cout.write((char *)lengths,sizeof(lengths));
                std::cout.write((char *)dirtyTiles.data(),size);std::cout.flush();continue;
            }
            if(metadata.words[15]==0x4652414d) {
                auto header=metadata.words;uint w=header[0],h=header[1],n=((w+63)/64)*((h+63)/64),extra=header[14];
                if(header[3]==100)header[4]=0;
                surfaceParameters.words.assign(pixels.words.begin(),pixels.words.begin()+extra);
                surfaceParameters.words[extra-2]=header[4];
                sourcePixels.words.assign(pixels.words.begin()+extra,pixels.words.end());
                if(tileQuality.size()!=n+1||header[5])tileQuality.assign(n+1,0);
                if(previousPixels.words.size()!=w*h)previousPixels.words.assign(w*h,0);
                dirtyTiles.resize(bk_progressive_frame_plan_words(n));currentPixels.words.resize(w*h);
                if(header[6])groups((n+63)/64,64,[](uint i,uint lane){idlePlan({i,0,0},lane);});
                else if((surfaceParameters.words[11]&2)&&!surfaceParameters.words[10]) {
                    groups((n+63)/64,64,[](uint i,uint lane){idlePlan({i,0,0},lane);});
                    uint count=bk_progressive_surface_comparisons(surfaceParameters.words.data());
                    groups(count,64,[](uint i,uint lane){framePlan({i,0,0},lane);});
                } else groups(n,64,[=](uint i,uint lane){framePlan({i%((w+63)/64),i/((w+63)/64),0},lane);});
                std::vector<uint> snapshot(n*2+3);std::vector<uint> payload[3];
                coefficients.resize(n*12288);
                std::vector<uint> passMeta[3];
                for(uint phase=0;phase<3;phase++) {
                    uint limit=phase?std::min(n,8u):n;auto &m=passMeta[phase];m.assign(std::max(16u,8+limit),0);
                    m[0]=limit;m[2]=header[2];m[3]=phase?0x100+phase:header[3]==100?0:0x100;
                    m[4]=phase?2:header[3]==100?0:1;m[5]=n;if(!phase){m[6]=w*4;m[7]=h;}
                }
                auto picture=std::move(currentPixels.words);currentPixels.words=std::move(passMeta[0]);
                selected75.words=std::move(passMeta[1]);selected100.words=std::move(passMeta[2]);
                groups(1,64,[](uint,uint lane){selectTiles({0,0,0},lane);});
                passMeta[0]=std::move(currentPixels.words);passMeta[1]=std::move(selected75.words);passMeta[2]=std::move(selected100.words);currentPixels.words=std::move(picture);
                for(uint phase=0;phase<(header[4]?3u:1u);phase++) {
                    uint limit=phase?std::min(n,8u):n;metadata.words=std::move(passMeta[phase]);
                    auto allocation=metadata.words;allocation[0]=limit;uint allocatedSlots=bk_progressive_slots(allocation.data());
                    segments.words.resize(bk_progressive_work_bytes(allocation.data())/4);output.words.resize(bk_progressive_scratch_bytes(allocation.data())/4);
                    info.assign(bk_progressive_info_bytes(allocation.data())/4,0);
                    pixels.words=header[6]?previousPixels.words:currentPixels.words;
                    uint args=n*2+3+phase*12;
                    if(!phase)groups(dirtyTiles[args]*3,128,[](uint i,uint lane){mainResident({i/3,i%3,0},lane);});
                    bool independent=!phase&&limit>=128;
                    groups(dirtyTiles[args+3]*3,64,[=](uint i,uint lane){
                        if(independent)encodeIndependent({i/3,i%3,0},lane);else encodeTiles({i/3,i%3,0},lane);
                    });
                    groups(1,64,[](uint,uint lane){indexSegments({0,0,0},lane);});
                    for(uint y=0;y<dirtyTiles[args+7];y++)for(uint x=0;x<dirtyTiles[args+6];x++)for(uint lane=0;lane<64;lane++)packSegments({x,y,0},lane);
                    uint slots=bk_progressive_slots(metadata.words.data());if(info[slots+1])throw std::runtime_error("frame overflow");
                    payload[phase].assign(output.words.begin(),output.words.begin()+info[slots]/4);
                    snapshot.insert(snapshot.end(),metadata.words.begin(),metadata.words.end());
                    snapshot.insert(snapshot.end(),info.begin(),info.begin()+allocatedSlots*2+16);
                }
                std::copy_n(dirtyTiles.begin(),n*2+3,snapshot.begin());
                if(!header[6])previousPixels.words=currentPixels.words;
                uint length[48]={n,(uint)snapshot.size()*4,(uint)payload[0].size()*4,(uint)payload[1].size()*4,(uint)payload[2].size()*4};
                uint size=length[1]+length[2]+length[3]+length[4];
                std::cout.write((char *)&size,4);std::cout.write((char *)length,sizeof(length));
                std::cout.write((char *)snapshot.data(),snapshot.size()*4);
                for(auto &p:payload)std::cout.write((char *)p.data(),p.size()*4);
                std::cout.flush();continue;
            }
            if(metadata.words[15]==0x53555246) {
                surfaceParameters.words.assign(metadata.words.begin(),metadata.words.begin()+12);
                uint extra=metadata.words[14];
                surfaceParameters.words.insert(surfaceParameters.words.end(),pixels.words.begin(),pixels.words.begin()+extra);
                uint sourceWords=surfaceParameters.words[2]*surfaceParameters.words[1]/4;
                uint w=surfaceParameters.words[4],h=surfaceParameters.words[5];
                sourcePixels.words.assign(pixels.words.begin()+extra,pixels.words.begin()+extra+sourceWords);
                previousPixels.words.assign(pixels.words.begin()+extra+sourceWords,pixels.words.end());
                currentPixels.words.resize(w*h);dirtyTiles.resize(((w+63)/64)*((h+63)/64));
                for(uint y=0;y<(h+63)/64;y++)for(uint x=0;x<(w+63)/64;x++) {
                    std::vector<std::thread> threads;
                    for(uint lane=0;lane<64;lane++)threads.emplace_back([=]{prepareTile({x,y,0},lane);});
                    for(auto &thread:threads)thread.join();
                }
                uint size=(w*h+(uint)dirtyTiles.size())*4,lengths[48]={w*h*4,(uint)dirtyTiles.size()};
                std::cout.write((char *)&size,4);std::cout.write((char *)lengths,sizeof(lengths));
                std::cout.write((char *)currentPixels.words.data(),w*h*4);
                std::cout.write((char *)dirtyTiles.data(),dirtyTiles.size()*4);std::cout.flush();continue;
            }
            bool tiled=metadata.words[15]==0x54494c45;
            if(tiled) {
                uint count=metadata.words[14];std::vector<uint> expanded(pixels.words.begin(),pixels.words.begin()+count);
                pixels.words.erase(pixels.words.begin(),pixels.words.begin()+count);metadata.words=expanded;
            }
            const uint *m=metadata.words.data();uint tiles=m[0],slots=bk_progressive_slots(m);
            coefficients.resize(m[5]*12288);
            segments.words.resize(bk_progressive_work_bytes(m)/4);output.words.resize(bk_progressive_scratch_bytes(m)/4);
            info.resize(bk_progressive_info_bytes(m)/4);
            if(m[4]!=2)groups(tiles*3,128,[=](uint i,uint lane){
                uint3 group={i/3,i%3,0};
                if(m[6])mainResident(group,lane);else transformTile(group,lane);
            });
            if(m[4]!=2)for(uint t=0;t<tiles;t++)for(uint c=0;c<3;c++)checkFloatReference(m[6]?2:0,t,c);
            bool independent=m[4]==2?tiles>16:tiles>=128;
            bool compact=m[4]==2 && tiles>16;
            if(compact)groups(tiles*3,64,[](uint i,uint lane){prepareUpgrade({i/3,i%3,0},lane);});
            uint width=independent && tiles<128?1:64,grids=independent?(tiles+width-1)/width:tiles;
            groups(grids*3,width,[=](uint i,uint lane){
                uint3 group={i/3,i%3,0};
                if(compact){if(width==1)encodeUpgradeSparse(group,lane);else encodeUpgrade(group,lane);}
                else if(independent){if(width==1)encodeIndependentSparse(group,lane);else encodeIndependent(group,lane);}
                else encodeTiles(group,lane);
            });
            groups(1,64,[](uint,uint lane){indexSegments({0,0,0},lane);});
            for(uint segment=0;segment<tiles*6;segment++)for(uint lane=0;lane<64;lane++)packSegments({segment%1024,segment/1024,0},lane);
            if(info[slots+1]||info[slots]>output.words.size()*4)return 4;
            uint size=info[slots];
            if(tiled){
                uint packed=size+slots*4,header[48]={slots};
                std::cout.write((char *)&packed,4);std::cout.write((char *)header,sizeof(header));std::cout.write((char *)info.data(),slots*4);
            }else{std::cout.write((char *)&size,4);std::cout.write((char *)info.data(),48*4);}
            std::cout.write((char *)output.words.data(),info[slots]); std::cout.flush();
        }
    } catch (const std::exception &error) { std::cerr<<error.what();return 5; }
}

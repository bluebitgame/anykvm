#include <cassert>
#include <cstddef>
#include <cstdint>
struct Buffer {uint32_t id;size_t bytes;int kind;};
struct Device {uint32_t next=0;int live=0;bool fail=false;};
#define BK_FRAME_BUFFER Buffer
#include "../frame_analyzer.h"

static int bk_frame_buffer_reserve(void *owner,Buffer *b,size_t bytes,int kind,char *,size_t) {
    auto &d=*static_cast<Device *>(owner);
    if(b->bytes>=bytes)return 0;
    if(d.fail)return -1;
    if(!b->id)d.live++;
    *b={++d.next,bytes,kind};return 0;
}
static void bk_frame_buffer_free(void *owner,Buffer *b) {
    if(b->id)static_cast<Device *>(owner)->live--;
    *b={};
}
int main() {
    Device device;bk_frame_analyzer a={},b={};char error[128]={};int reset;
    uint32_t key[]={64,64,0,0,64,64,0,0,64,64,0,0};
    auto prepare=[&](uint32_t mode=6) {
        return bk_frame_surface_prepare(&device,&a,key,mode,BK_FRAME_SEPARATE|BK_FRAME_PROGRESSIVE,4,&reset,error,sizeof(error));
    };
    assert(prepare()==0&&reset&&device.live==4&&!a.valid);
    assert(bk_frame_analyzer_commit(&a)<0);
    uint32_t current=a.current.id,previous=a.previous.id;
    bk_frame_analyzer_ready(&a);assert(bk_frame_analyzer_commit(&a)==0&&a.valid);
    assert(a.previous.id==current&&a.current.id==previous);
    assert(bk_frame_analyzer_commit(&a)==0&&a.previous.id==current);

    // Dropped prepares never replace the last committed baseline.
    assert(prepare()==0&&!reset);bk_frame_analyzer_ready(&a);
    assert(prepare()==0&&!reset&&a.previous.id==current&&!a.prepared);
    key[2]=512;assert(prepare()==0&&!reset); // Row stride is not sampling geometry.
    key[10]=1;assert(prepare()==0&&reset);key[10]=0;
    bk_frame_analyzer_ready(&a);assert(bk_frame_analyzer_commit(&a)==0);
    key[3]=90;assert(prepare()==0&&reset); // Rotation changes every sampled pixel.
    bk_frame_analyzer_ready(&a);assert(bk_frame_analyzer_commit(&a)==0);
    assert(prepare(7)==0&&reset); // Coefficient quality changes invalidate reuse.
    bk_frame_analyzer_ready(&a);assert(bk_frame_analyzer_commit(&a)==0);

    // Failed growth retains owned resources, but cannot advertise a valid frame.
    current=a.current.id;previous=a.previous.id;device.fail=true;key[4]=128;
    assert(prepare(7)<0&&!a.valid&&!a.prepared);
    assert(a.current.id==current&&a.previous.id==previous&&device.live==4);
    device.fail=false;assert(prepare(7)==0&&reset);
    bk_frame_analyzer_ready(&a);assert(bk_frame_analyzer_commit(&a)==0);

    // JPEG updates in place. A later failure must force a full refresh, while
    // each encoder instance retains an independent baseline and transaction.
    auto inplace=[&](){return bk_frame_analyzer_prepare(&device,&b,64,64,key,sizeof(key),0,0,4,0,&reset,error,sizeof(error));};
    assert(inplace()==0&&reset&&device.live==6);
    bk_frame_analyzer_ready(&b);assert(bk_frame_analyzer_commit(&b)==0);
    assert(inplace()==0&&!reset&&!b.valid&&a.valid);
    bk_frame_analyzer_invalidate(&b);assert(inplace()==0&&reset);
    bk_frame_analyzer_ready(&b);assert(bk_frame_analyzer_commit(&b)==0);
    assert(bk_frame_analyzer_commit(&b)==0&&device.live==6);
    bk_frame_analyzer_free(&device,&a);bk_frame_analyzer_free(&device,&b);
    assert(device.live==0&&!a.key&&!b.key);
    // Retained sources allocate quality only, preserve transaction validity,
    // and force refresh when switching to or from materialized pixels.
    key[3]=0;key[4]=64;
    auto retained=[&](){return bk_frame_surface_prepare(&device,&a,key,6,BK_FRAME_RETAINED|BK_FRAME_PROGRESSIVE,0,&reset,error,sizeof(error));};
    assert(!retained()&&reset&&device.live==1&&!a.current.id&&!a.previous.id);
    bk_frame_analyzer_ready(&a);assert(!bk_frame_analyzer_commit(&a));
    assert(!retained()&&!reset&&a.valid&&device.live==1);
    assert(!prepare()&&reset&&device.live==4);
    bk_frame_analyzer_ready(&a);assert(!bk_frame_analyzer_commit(&a));
    assert(!retained()&&reset&&device.live==2); // Existing flag storage is reusable.
    bk_frame_analyzer_free(&device,&a);assert(device.live==0);

}

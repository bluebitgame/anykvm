#import "../progressive_darwin.m"
#include <assert.h>
typedef struct {uint32_t *data;size_t size;} words;
static words makeWords(size_t n){words w={calloc(n,4),n};assert(w.data);return w;}
static words cloneWords(words w){words copy=makeWords(w.size);memcpy(copy.data,w.data,w.size*4);return copy;}

static void reference(uint32_t *plan,uint32_t *quality,words *meta,uint n,uint budget) {
    for(uint phase=0;phase<(budget?3u:1u);phase++) {
        uint32_t *m=meta[phase].data;uint count=0,limit=m[0],target=phase?phase==1?75:100:m[4]?50:100;
        uint candidate=(phase?4u:3u)|(target<<8),start=phase?quality[n]%n:0;
        for(uint j=0;j<n;j++) {
            uint i=(start+j)%n;
            if(!phase&&(plan[i]==1||plan[i]==2))quality[i]=100;
            if(plan[i]!=candidate||count>=limit||(phase&&plan[n]>=plan[n+2]))continue;
            m[8+count++]=i;quality[i]=target;plan[i]|=0x80000000u;
            if(phase){plan[n]++;quality[n]=(i+1)%n;}
        }
        m[0]=count;m[1]=(m[1]&1)|(!phase&&limit>=128?2:0);
        if(phase==2||(!phase&&!budget)) {
            uint pending=0;for(uint i=0;i<n;i++) {
                pending+=quality[i]==50||quality[i]==75;
                plan[i]=(plan[i]&0x80000000u)||plan[i]==1||plan[i]==2?plan[i]&0x7fffffffu:0;
            }
            plan[n+1]=pending;
        }
    }
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3);char error[8192]={0};NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]],*surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    bk_metal_progressive *p=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p);
    if(bk_metal_progressive_surface_init(p,surface.bytes,surface.length,error,sizeof(error))){fprintf(stderr,"%s\n",error);return 1;}
    const uint sizes[]={1,2,63,64,65,127,128,129,920},targets[]={50,100},budgets[]={0,1,8,64,16384};
    for(uint ni=0;ni<9;ni++)for(uint ti=0;ti<2;ti++)for(uint bi=0;bi<5;bi++)for(uint ci=0;ci<3;ci++) {
        uint n=sizes[ni],target=targets[ti],requested=budgets[bi],start=ci==0?0:ci==1?n/2:n-1;
        uint budget=target==100?0:requested,random=17;
        words plan=makeWords(bk_progressive_frame_plan_words(n)),quality=makeWords(n+1),m[3];
        for(uint i=0;i<n;i++) {
            random=random*1664525+1013904223;
            uint kind=(random>>24)%6;
            plan.data[i]=kind==0?0:kind==1?1:kind==2?2:kind==3?3|(target<<8):4|((kind==4?75:100)<<8);
            quality.data[i]=kind==4?50:kind==5?75:100;
            plan.data[n+3+i]=random;
        }
        quality.data[n]=start;plan.data[n+2]=budget;
        for(uint phase=0;phase<3;phase++) {
            uint limit=phase?MIN(n,budget):n;m[phase]=makeWords(MAX(16u,8+limit));
            m[phase].data[0]=limit;m[phase].data[2]=6;m[phase].data[3]=phase?0x100+phase:target==100?0:0x100;m[phase].data[4]=phase?2:target==100?0:1;m[phase].data[5]=n;
        }
        words expectedPlan=cloneWords(plan),expectedQuality=cloneWords(quality),expectedMeta[3]={cloneWords(m[0]),cloneWords(m[1]),cloneWords(m[2])};
        reference(expectedPlan.data,expectedQuality.data,expectedMeta,n,budget);
        id<MTLBuffer> gpu[5];gpu[0]=[p->device newBufferWithBytes:plan.data length:plan.size*4 options:MTLResourceStorageModeShared];
        gpu[1]=[p->device newBufferWithBytes:quality.data length:quality.size*4 options:MTLResourceStorageModeShared];
        for(uint i=0;i<3;i++)gpu[i+2]=[p->device newBufferWithBytes:m[i].data length:m[i].size*4 options:MTLResourceStorageModeShared];
        id<MTLCommandBuffer> command=[p->queue commandBuffer];id<MTLComputeCommandEncoder> e=[command computeCommandEncoder];
        [e setComputePipelineState:p->select_tiles];for(uint i=0;i<5;i++)[e setBuffer:gpu[i] offset:0 atIndex:i];
        [e dispatchThreadgroups:MTLSizeMake(1,1,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];[e endEncoding];assert(!metal_wait(command,error,sizeof(error)));
        assert(!memcmp(gpu[0].contents,expectedPlan.data,(n*2+3)*4));assert(!memcmp(gpu[1].contents,expectedQuality.data,(n+1)*4));
        for(uint phase=0;phase<(budget?3u:1u);phase++) {
            uint32_t *actual=(uint32_t *)gpu[phase+2].contents;uint count=expectedMeta[phase].data[0];
            assert(!memcmp(actual,expectedMeta[phase].data,(8+count)*4));
            uint32_t *args=(uint32_t *)gpu[0].contents+n*2+3+phase*12;
            assert(args[0]==count&&args[1]==(!phase&&target==100?1u:3u));
            assert(args[6]==MIN(count*6,1024u)&&args[7]==(count*6+1023)/1024);
        }
        for(int i=0;i<5;i++)[gpu[i] release];
        free(plan.data);free(quality.data);free(expectedPlan.data);free(expectedQuality.data);for(int i=0;i<3;i++){free(m[i].data);free(expectedMeta[i].data);}
    }
    bk_metal_progressive_free(p);puts("parallel three-queue collection matches serial budget/cursor policy");
}}

#define main snapshot_fixture_main
#include "progressive_snapshot_metal.m"
#undef main
#include "../../rdp/progressive_damage.h"

static void checkDamage(NSData *shader,NSData *surface,int immutable,uint rotation,int scaled) {
    uint sw=67,sh=65,rw=rotation%180?sh:sw,rh=rotation%180?sw:sh,w=scaled?193:rw,h=scaled?131:rh,fw=w,fh=h;
    if((uint64_t)rw*h>(uint64_t)rh*w)fh=(uint64_t)rh*w/rw;else fw=(uint64_t)rw*h/rh;
    uint base[12]={sw,sh,0,rotation,w,h,(w-fw)/2,(h-fh)/2,fw,fh,0,0},n=((w+63)/64)*((h+63)/64);
    char error[8192]={0};bk_metal_progressive *p[2]={0};
    for(int i=0;i<2;i++){p[i]=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p[i]);assert(!bk_metal_progressive_surface_init(p[i],surface.bytes,surface.length,error,sizeof(error)));}
    CVPixelBufferRef image=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
    assert(!CVPixelBufferCreate(NULL,sw,sh,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
    CVPixelBufferLockBaseAddress(image,0);uint8_t *pixels=CVPixelBufferGetBaseAddress(image);size_t pitch=CVPixelBufferGetBytesPerRow(image);
    for(uint y=0;y<sh;y++)for(uint x=0;x<sw;x++){uint pixel=0xff000000u|((x*17+y*3)&255u)|(((x*7+y*11)&255u)<<8)|(((x*5+y*13)&255u)<<16);memcpy(pixels+y*pitch+x*4,&pixel,4);}CVPixelBufferUnlockBaseAddress(image,0);
    bk_rfx_damage_state state={9,1,sw,sh};
    for(uint step=0;step<5;step++) {
        if(step&&immutable) {
            CVPixelBufferRef next=NULL;assert(!CVPixelBufferCreate(NULL,sw,sh,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&next));
            CVPixelBufferLockBaseAddress(image,kCVPixelBufferLock_ReadOnly);CVPixelBufferLockBaseAddress(next,0);
            uint8_t *source=CVPixelBufferGetBaseAddress(image),*target=CVPixelBufferGetBaseAddress(next);
            size_t oldPitch=CVPixelBufferGetBytesPerRow(image),newPitch=CVPixelBufferGetBytesPerRow(next);
            for(uint y=0;y<sh;y++)memcpy(target+y*newPitch,source+y*oldPitch,sw*4);
            CVPixelBufferUnlockBaseAddress(next,0);CVPixelBufferUnlockBaseAddress(image,kCVPixelBufferLock_ReadOnly);CFRelease(image);image=next;
            pitch=newPitch;
        }
        bk_rfx_damage_rect r={32,32,33,33};bk_rfx_damage damage={.stream=9,.previous=step,.sequence=step+1,.width=sw,.height=sh,.valid=1,.rects=step==1||step==3?&r:NULL,.rect_count=step==1||step==3?1u:0u};
        if(step==1||step==3){CVPixelBufferLockBaseAddress(image,0);pixels=CVPixelBufferGetBaseAddress(image);pitch=CVPixelBufferGetBytesPerRow(image);pixels[32*pitch+32*4]^=0x7f;CVPixelBufferUnlockBaseAddress(image,0);}
        uint8_t *mask=calloc(n,1);uint32_t *hint=calloc(13+n,4);memcpy(hint,base,48);size_t words=12;
        if(step>0&&step<4) {
            assert(bk_rfx_damage_candidates(mask,&state,&damage,w,h,rotation,base[6],base[7],fw,fh,0));
            hint[11]=2;for(uint i=0;i<n;i++)if(mask[i])hint[13+hint[12]++]=i;words=13+hint[12];
        }
        bk_metal_job *jobs[2][3]={0};
        for(uint i=0;i<2;i++) {
            const uint32_t *params=i?base:hint;size_t count=i?12:words;
            int status=immutable?bk_metal_frame_submit_snapshot(p[i],(uintptr_t)image,params,count,6,8,50,jobs[i],error,sizeof(error)):
                bk_metal_frame_submit(p[i],(uintptr_t)image,params,count,6,8,50,jobs[i],error,sizeof(error));
            if(status){fprintf(stderr,"%s\n",error);abort();}
        }
        for(uint phase=0;phase<3;phase++) {
            uint8_t *out[2]={0};size_t bytes[2]={0};uint32_t *lengths[2]={calloc(MAX(48,n*6),4),calloc(MAX(48,n*6),4)};
            for(int i=0;i<2;i++)assert(!bk_metal_job_wait(jobs[i][phase],out+i,bytes+i,lengths[i],error,sizeof(error)));
            assert(bytes[0]==bytes[1]&&!memcmp(out[0],out[1],bytes[0]));assert(!memcmp(lengths[0],lengths[1],MAX(48,n*6)*4));
            for(int i=0;i<2;i++){free(out[i]);free(lengths[i]);}
        }
        uint32_t *plans[2]={calloc(n*2+3,4),calloc(n*2+3,4)};
        for(int i=0;i<2;i++)bk_metal_job_selection(jobs[i][0],NULL,plans[i]);if(memcmp(plans[0],plans[1],(n+3)*4)){fprintf(stderr,"plan mismatch immutable=%d rotation=%u scaled=%d step=%u\n",immutable,rotation,scaled,step);abort();}
        for(uint i=0;i<n;i++)if(plans[0][i]==1)assert(plans[0][n+3+i]==plans[1][n+3+i]);
        for(int i=0;i<2;i++){for(int j=0;j<3;j++)bk_metal_job_recycle(p[i],jobs[i][j]);free(plans[i]);}
        state.sequence=damage.sequence;free(hint);free(mask);
    }
    for(int i=0;i<2;i++)bk_metal_progressive_free(p[i]);CFRelease(image);
    printf("damage immutable=%d rotation=%u scaled=%d exact float output/history passed\n",immutable,rotation,scaled);
}
static void finishSparse(bk_metal_progressive **p,bk_metal_job *jobs[2][3],uint tiles) {
    char error[8192]={0};
    for(int phase=0;phase<3;phase++) {
        assert((jobs[0][phase]!=NULL)==(jobs[1][phase]!=NULL));if(!jobs[0][phase])continue;
        uint8_t *data[2]={0};size_t bytes[2]={0};uint32_t lengths[2][48]={0},ids[2][6]={0},counts[2]={0};
        for(int i=0;i<2;i++){assert(!bk_metal_job_wait(jobs[i][phase],&data[i],&bytes[i],lengths[i],error,sizeof(error)));counts[i]=bk_metal_job_selection(jobs[i][phase],ids[i],NULL);}
        assert(counts[0]==counts[1]&&bytes[0]==bytes[1]);assert(!memcmp(lengths[0],lengths[1],counts[0]*6*4));assert(!memcmp(ids[0],ids[1],counts[0]*4));assert(!bytes[0]||!memcmp(data[0],data[1],bytes[0]));free(data[0]);free(data[1]);
    }
    uint32_t plans[2][15]={0};for(int i=0;i<2;i++)bk_metal_job_selection(jobs[i][0],NULL,plans[i]);
    assert(!memcmp(plans[0],plans[1],(tiles+3)*4));for(uint t=0;t<tiles;t++)if(plans[0][t]==1)assert(plans[0][t+tiles+3]==plans[1][t+tiles+3]);
    for(int i=0;i<2;i++)for(int phase=0;phase<3;phase++)if(jobs[i][phase])bk_metal_job_recycle(p[i],jobs[i][phase]);
}
static void checkCopyDamage(NSData *shader,NSData *surface) {
    char error[8192]={0};bk_metal_progressive *p[2]={0};bk_metal_job *jobs[2][3]={0};
    for(int i=0;i<2;i++){p[i]=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p[i]);assert(!bk_metal_progressive_surface_init(p[i],surface.bytes,surface.length,error,sizeof(error)));}
    uint32_t base[24]={130,70,0,0,130,70,0,0,130,70,0,0};
    CVPixelBufferRef before=picture(0),after=picture(3);
    for(int i=0;i<2;i++)assert(!bk_metal_frame_submit(p[i],(uintptr_t)before,base,12,6,0,100,jobs[i],error,sizeof(error)));
    finishSparse(p,jobs,6);
    base[11]=1;for(int i=12;i<24;i++)base[i]=0xffffffff;base[14]=base[15]=0;
    uint32_t sparse[27];memcpy(sparse,base,sizeof(base));sparse[11]=3;sparse[24]=2;sparse[25]=0;sparse[26]=1;
    assert(!bk_metal_frame_submit(p[0],(uintptr_t)after,sparse,27,6,0,100,jobs[0],error,sizeof(error)));
    assert(!bk_metal_frame_submit(p[1],(uintptr_t)after,base,24,6,0,100,jobs[1],error,sizeof(error)));
    finishSparse(p,jobs,6);for(int i=0;i<2;i++)bk_metal_progressive_free(p[i]);CFRelease(before);CFRelease(after);
    puts("materialized sparse COPY preserves both pixel histories");
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]],*surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    checkCopyDamage(shader,surface);
    for(int immutable=0;immutable<2;immutable++)for(uint rotation=0;rotation<360;rotation+=90)for(int scaled=0;scaled<2;scaled++)checkDamage(shader,surface,immutable,rotation,scaled);
}}

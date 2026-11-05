#import "../progressive_darwin.m"
#include <assert.h>

// A driver may reject only one quality specialization. Preserve the required
// independent stream path and cache the unsupported optional profile.
static id<MTLComputePipelineState> reject_optional_100(bk_metal_progressive *p,NSString *source,
    NSString *name,int pass,bool wide,char *error,size_t capacity) {
    if(pass==2 && p->building_quality==0x102 &&
       (([name isEqualToString:@"progressiveEntropy"] && !wide) || [name hasPrefix:@"progressiveUpgrade"])) {
        metal_error(error,capacity,@"injected optional UPGRADE100 compiler failure");return nil;
    }
    return metal_pipeline(p,source,name,pass,wide,error,capacity);
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==2);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    for(int reduced=0;reduced<2;reduced++) {
        char error[8192]={0};bk_metal_progressive *p[2]={
            metal_new_options(shader.bytes,shader.length,metal_pipeline,reduced,error,sizeof(error)),
            metal_new_options(shader.bytes,shader.length,reject_optional_100,reduced,error,sizeof(error))};
        assert(p[0]&&p[1]);NSUInteger cached[2]={0};
        for(int repeat=0;repeat<2;repeat++)for(uint n=8;n<=17;n+=9) {
            uint words=MAX(16u,8+n),slots=MAX(48u,n*6);uint32_t *m=calloc(words,4);
            m[0]=m[5]=n;m[2]=6;for(uint i=0;i<n;i++)m[8+i]=i;
            uint8_t *pixels=malloc(n*16384);for(uint i=0;i<n*16384;i++)pixels[i]=(i*73+i/7)&255;
            for(uint phase=0;phase<3;phase++) {
                m[3]=0x100+phase;m[4]=phase?2:1;uint8_t *out[2]={0};size_t bytes[2]={0};uint32_t *lengths[2]={calloc(slots,4),calloc(slots,4)};
                for(int backend=0;backend<2;backend++) {
                    int status=bk_metal_progressive_run_tiles(p[backend],pixels,phase?4:n*16384,m,words,&out[backend],&bytes[backend],lengths[backend],error,sizeof(error));
                    if(status){fprintf(stderr,"%s\n",error);abort();}
                }
                assert(bytes[0]==bytes[1] && !memcmp(out[0],out[1],bytes[0]) && !memcmp(lengths[0],lengths[1],n*6*4));
                for(int i=0;i<2;i++){free(out[i]);free(lengths[i]);}
            }
            free(pixels);free(m);
            if(n==17)for(int i=0;i<2;i++) {
                NSUInteger count=p[i]->compiled_pipelines.count;
                if(repeat)assert(count==cached[i]);else cached[i]=count;
            }
        }
        assert(p[1]->disabled_optional_profiles.count==2);
        for(int i=0;i<2;i++)bk_metal_progressive_free(p[i]);
        printf("reduced=%d macro profiles, exact quality fallback and warm pipeline reuse passed\n",reduced);
    }
    return 0;
}}

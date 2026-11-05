#import "../progressive_darwin.m"
#include <assert.h>
#include "progressive_float_reference.inc"

int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==2);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    for(int reduced=0;reduced<2;reduced++) {
        char error[8192]={0};bk_metal_progressive *p=bk_metal_progressive_new_options(shader.bytes,shader.length,reduced,error,sizeof(error));
        if(!p){fprintf(stderr,"%s\n",error);return 1;}
        for(uint pattern=0;pattern<5;pattern++) {
            uint8_t pixels[16384];uint random=103;
            for(uint y=0;y<64;y++)for(uint x=0;x<64;x++) {
                for(uint c=0;c<3;c++) {
                    random=random*1664525+1013904223;
                    uint value=pattern==0?random>>24:pattern==1?(x*(c+1)+y*(3-c))/2:
                        pattern==2?23+(x/16)*41+(y/16)*17:pattern==3?(((x+y)&1)?255:0):
                        (((x==63)!=(y==63))?255:0);
                    pixels[(y*64+x)*4+c]=(uint8_t)value;
                }
                pixels[(y*64+x)*4+3]=(uint8_t)(x+y);
            }
            for(uint quant=6;quant<=15;quant++)for(uint first=0;first<2;first++) {
                uint32_t metadata[16]={1,0,quant,first?0x100u:0,first,1};
                uint8_t *out=NULL;size_t bytes=0;uint32_t lengths[48]={0};
                assert(!bk_metal_progressive_run_tiles(p,pixels,sizeof(pixels),metadata,16,&out,&bytes,lengths,error,sizeof(error)));free(out);
                checkFloatingCoefficientsAt(p,pixels,quant,first!=0);
                if(first)for(uint quality=0x101;quality<=0x102;quality++) {
                    metadata[3]=quality;metadata[4]=2;
                    assert(!bk_metal_progressive_run_tiles(p,pixels,4,metadata,16,&out,&bytes,lengths,error,sizeof(error)));free(out);
                    // Refinement changes prepared high halves, not the full coefficients.
                    checkFloatingCoefficientsAt(p,pixels,quant,true);
                }
            }
        }
        bk_metal_progressive_free(p);
    }
}}

/* Compare raw vertical samples, quantized coefficients, retained cache and
 * complete encoded packets. Asymmetric inputs expose accidental rotation. */
#include "../progressive_native.c"
#include "../progressive_avx2.c"
#include "../progressive_avx512.c"

int main(void) {
    char error[256];
    rfx_encoder *a=bk_rfx_open(error,sizeof(error)),*b=bk_rfx_open(error,sizeof(error));
    if(!a||!b)return 1;
    unsigned tiers[]={0,1,2,3,4,7},state=17293,checks=0;
    for(unsigned tier=0;tier<6;tier++) {
        if(!bk_rfx_set_simd(a,tiers[tier])||!bk_rfx_set_simd(b,tiers[tier]))continue;
        for(unsigned pattern=0;pattern<20;pattern++)for(unsigned layout=0;layout<3;layout++) {
            unsigned rows=layout==0?1:layout==1?2:16;
            unsigned bytes=4096/rows,pitch=bytes+64;
            uint8_t packed[3][8192];int16_t expanded[3][4096];
            bk_ict8_planes input={.rows=rows};
            for(unsigned c=0;c<3;c++) {
                input.plane[c]=packed[c];input.pitch[c]=pitch;
                memset(packed[c],0xcd,sizeof(packed[c]));
                for(unsigned y=0;y<64;y++)for(unsigned x=0;x<64;x++) {
                    state^=state<<13;state^=state>>17;state^=state<<5;
                    unsigned code=pattern==0?128:pattern==1?0:pattern==2?255:
                        pattern==3?((x+y)&1)*255:pattern==4?((x*17+y*39+c*43)&255):
                        pattern<10?((y==pattern-5||y==63)?255:0):state&255;
                    unsigned off=x*64+y;
                    packed[c][(off/bytes)*pitch+off%bytes]=(uint8_t)code;
                    expanded[c][y*64+x]=(int16_t)((int)code*32-4096);
                }
            }
            for(unsigned reduced=0;reduced<2;reduced++)for(unsigned quant=6;quant<=15;quant+=9) {
                bk_rfx_set_quantization(a,quant);bk_rfx_set_quantization(b,quant);
                for(unsigned c=0;c<3;c++) {
                    first_vertical(expanded[c],a->vertical.narrow,reduced,tiers[tier]);
                    if(reduced)mrt8_vertical_reduced(input.plane[c],pitch,rows,b->vertical.narrow,tiers[tier]);
                    else mrt8_vertical(input.plane[c],pitch,rows,b->vertical.narrow,tiers[tier]);
                    if(memcmp(a->vertical.narrow,b->vertical.narrow,8192)) {
                        fprintf(stderr,"vertical mismatch tier=%u pattern=%u rows=%u reduced=%u\n",tiers[tier],pattern,rows,reduced);return 2;
                    }
                    if(reduced)dwt_reduce(expanded[c],&a->vertical,a->bands,a->coeffs,quant,tiers[tier]);
                    else dwt(a,expanded[c]);
                    dwt_mrt8(b,&input,c,reduced,NULL,0);
                    if(memcmp(a->coeffs,b->coeffs,16384)) {
                        fprintf(stderr,"coefficients mismatch tier=%u pattern=%u rows=%u reduced=%u\n",tiers[tier],pattern,rows,reduced);return 3;
                    }
                }
            }
            anykvm_rfx_rect rect={0,0,64,64};
            int16_t ca[12288],cb[12288];
            const uint8_t *oa,*ob;size_t na,nb;
            for(unsigned quant=6;quant<=15;quant+=9)for(unsigned quality=0;quality<2;quality++) {
                bk_rfx_set_quantization(a,quant);bk_rfx_set_quantization(b,quant);
                memset(ca,0,sizeof(ca));memset(cb,0,sizeof(cb));
                int passes[]={ANYKVM_RFX_SIMPLE,ANYKVM_RFX_FIRST,ANYKVM_RFX_UPGRADE,ANYKVM_RFX_UPGRADE};
                for(unsigned k=0;k<4;k++) {
                    unsigned extra=quality?(k<2?0x100:k==2?0x101:0x102):2;
                    if(!bk_rfx_run_pass(a,(const uint8_t*)expanded,sizeof(expanded),ANYKVM_RFX_ICT,64,64,&rect,1,1,1,passes[k],extra,ca,12288,&oa,&na,error,sizeof(error))||
                       !bk_rfx_run_pass(b,(const uint8_t*)&input,sizeof(input),ANYKVM_RFX_ICT8_TRANSPOSED,64,64,&rect,1,1,1,passes[k],extra,cb,12288,&ob,&nb,error,sizeof(error))) {
                        fprintf(stderr,"encode failed: %s\n",error);return 4;
                    }
                    if(na!=nb||memcmp(oa,ob,na)||memcmp(ca,cb,sizeof(ca))) {
                        fprintf(stderr,"packet/cache mismatch tier=%u pattern=%u rows=%u quant=%u pass=%d extra=%u\n",tiers[tier],pattern,rows,quant,passes[k],extra);return 5;
                    }
                    checks++;
                }
            }
        }
        printf("tier %u passed\n",tiers[tier]);
    }
    printf("%u packet/cache checks passed\n",checks);
    bk_rfx_close(a);bk_rfx_close(b);return 0;
}

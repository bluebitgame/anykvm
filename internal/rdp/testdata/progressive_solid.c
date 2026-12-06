/* Exercise the real native GPU command builder without creating a GPU device. */
#include "../progressive_gpu_stream.c"
#include "progressive_solid_stubs.h"
#ifdef _WIN32
#include <io.h>
#include <fcntl.h>
#endif
int main(void) {
#ifdef _WIN32
    _setmode(_fileno(stdin),_O_BINARY);_setmode(_fileno(stdout),_O_BINARY);
#endif
    uint32_t cases=0;if(fread(&cases,4,1,stdin)!=1)return 1;
    for(unsigned test=0;test<cases;test++) {
        uint32_t header[3];if(fread(header,4,3,stdin)!=3)return 2;
        unsigned w=header[0],h=header[1],n=header[2];
        if(!w||!h||w>16384||h>16384||n!=((w+63)/64)*((h+63)/64))return 3;
        uint32_t *plan=calloc(n*2+3,4);if(!plan)return 4;
        if(fread(plan,4,n,stdin)!=n||fread(plan+n+3,4,n,stdin)!=n)return 5;
        bk_progressive_frame_output output={0};output.tiles=n;output.plan=plan;
        bk_gpu_stream_frame frame={0};frame.input.width=w;frame.input.height=h;frame.output=&output;
        for(unsigned i=0;i<n;i++)frame.plan.solid+=(plan[i]&255)==1;
        if(!controls(&frame))return 6;
        uint32_t bytes=(uint32_t)frame.controls_bytes;
        if(fwrite(&bytes,4,1,stdout)!=1||fwrite(frame.controls,1,bytes,stdout)!=bytes)return 7;
        free(frame.controls);free(plan);
    }
    return 0;
}

#include "wasapi_queue.h"
#include <assert.h>
#include <stdlib.h>
#include <stdio.h>

int main(void) {
    bk_pcm_queue q={0};uint64_t epoch,captured;int64_t pts;
    uint8_t *input=calloc(1,BK_PCM_QUEUE_BYTES*2),*out=malloc(BK_PCM_QUEUE_BYTES);
    assert(input && out);
    const uint64_t clock=100000000u; // Injected native clock, not wall time.
    assert(!bk_pcm_queue_push_timed(&q,input,480*BK_PCM_FRAME_BYTES,0,0,clock,5000));
    assert(bk_pcm_queue_read_timed(&q,out,48*BK_PCM_FRAME_BYTES,&epoch,&captured,&pts)==48*BK_PCM_FRAME_BYTES);
    assert(captured==clock && pts==5000);
    // Idle consumers retain the age of acquisition; partial reads advance to
    // the first remaining sample without repeatedly rounding a time delta.
    assert(bk_pcm_queue_read_timed(&q,out,BK_PCM_FRAME_BYTES,&epoch,&captured,&pts)==BK_PCM_FRAME_BYTES);
    assert(captured==clock+10000 && pts==6000);
    assert(bk_pcm_capture_age(clock+5000000,captured)==4990000);
    bk_pcm_queue_reset(&q);
    assert(!bk_pcm_queue_push_timed(&q,input,BK_PCM_QUEUE_BYTES,0,0,clock,0));
    assert(bk_pcm_queue_read_timed(&q,out,47*BK_PCM_FRAME_BYTES,&epoch,&captured,&pts)==47*BK_PCM_FRAME_BYTES);
    uint64_t before=epoch;
    assert(!bk_pcm_queue_push_timed(&q,input,48*BK_PCM_FRAME_BYTES,0,0,clock+1000000,100000));
    assert(bk_pcm_queue_read_timed(&q,out,BK_PCM_FRAME_BYTES,&epoch,&captured,&pts)==BK_PCM_FRAME_BYTES);
    assert(epoch>before && captured==clock+10000 && pts==1000); // First retained sample is 48.
    // One oversized packet trims its own prefix and carries matching metadata.
    before=epoch;
    assert(!bk_pcm_queue_push_timed(&q,input,BK_PCM_QUEUE_BYTES+480*BK_PCM_FRAME_BYTES,0,0,clock,0));
    assert(bk_pcm_queue_read_timed(&q,out,BK_PCM_FRAME_BYTES,&epoch,&captured,&pts)==BK_PCM_FRAME_BYTES);
    assert(epoch>before && captured==clock+100000 && pts==10000);
    before=epoch;
    assert(!bk_pcm_queue_push_timed(&q,NULL,2*BK_PCM_FRAME_BYTES,1,1,clock+2000000,200000));
    assert(bk_pcm_queue_read_timed(&q,out,BK_PCM_QUEUE_BYTES,&epoch,&captured,&pts)==2*BK_PCM_FRAME_BYTES);
    assert(epoch>before && captured==clock+2000000 && pts==200000);
    for(size_t i=0;i<2*BK_PCM_FRAME_BYTES;i++)assert(out[i]==0);
    assert(bk_pcm_capture_age(clock,0)==UINT64_MAX && bk_pcm_capture_age(clock,clock+1)==0);
    assert(bk_pcm_queue_push_timed(&q,input,BK_PCM_FRAME_BYTES,0,0,UINT64_MAX,0)<0);
    free(input);free(out);puts("native acquisition age, wrap, overflow and partial reads: PASS");return 0;
}

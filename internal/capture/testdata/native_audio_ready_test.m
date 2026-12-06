// Exercise the actual audio ring and synchronized notification registration.
#import "../audio_darwin.m"
#include <assert.h>
#include <stdatomic.h>
static _Atomic int calls;
static void ready(uintptr_t context) { assert(context == 42); atomic_fetch_add(&calls, 1); }
static void *writer(void *unused) {
    uint8_t data[4] = {1,2,3,4};
    for (int i=0; i<10000; i++) audio_ring_write(data, sizeof(data));
    return NULL;
}
int main(void) {
    audio_buf_destroy();
    audio_buf_set_ready(ready, 42);
    assert(!atomic_load(&calls));
    uint8_t data[4] = {1,2,3,4}, out[8];
    audio_ring_write(data, sizeof(data));
    assert(atomic_load(&calls) == 1);
    // Read immediately even though less than a normal audio chunk is ready.
    assert(audio_buf_read(out, sizeof(out)) == 4 && !memcmp(data,out,4));
    assert(audio_buf_read(out, sizeof(out)) == 0);
    audio_buf_set_ready(NULL, 0);
    audio_ring_write(data, sizeof(data));
    audio_buf_set_ready(ready, 42); // Output produced before registration wakes too.
    assert(atomic_load(&calls) == 2);
    pthread_t thread; assert(!pthread_create(&thread,NULL,writer,NULL));
    audio_buf_set_ready(NULL,0);
    int detached = atomic_load(&calls);
    pthread_join(thread,NULL);
    assert(atomic_load(&calls) == detached);
    audio_buf_destroy();
    return 0;
}

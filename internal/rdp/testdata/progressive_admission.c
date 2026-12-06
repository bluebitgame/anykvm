// Exercise the production admission predicate, release wake and cancellation.
#include "../progressive_stream.c"
#include <assert.h>
#include <stdatomic.h>
#include <unistd.h>
static atomic_int entered, finished;
static int result, cancelled;
static void *waiter(void *arg) {
  atomic_store(&entered,1);
  result=bk_rfx_stream_wait_available(arg,&cancelled);
  atomic_store(&finished,1);
  return NULL;
}
static void begin(bk_rfx_stream_pool *p,rfx_thread_t *thread) {
  atomic_store(&entered,0);atomic_store(&finished,0);
  assert(!rfx_thread_create(thread,NULL,waiter,p));
  while(!atomic_load(&entered)) usleep(100);
}
int main(void) {
  bk_rfx_stream_pool pool={0};
  rfx_mutex_init(&pool.mutex,NULL);rfx_cond_init(&pool.available,NULL);
  assert(bk_rfx_stream_wait_available(&pool,&cancelled)==1);
  pool.resident=2;
  rfx_thread_t thread;begin(&pool,&thread);
  // A spurious wake must not admit a third resident frame.
  rfx_mutex_lock(&pool.mutex);rfx_cond_broadcast(&pool.available);rfx_mutex_unlock(&pool.mutex);
  usleep(10000);assert(!atomic_load(&finished));
  // Actual release publishes residency and wakes the producer.
  bk_rfx_stream_frame *frame=calloc(1,sizeof(*frame));
  frame->pool=&pool;frame->done=1;
  rfx_mutex_init(&frame->mutex,NULL);rfx_cond_init(&frame->changed,NULL);
  bk_rfx_stream_release(frame);
  rfx_thread_join(thread,NULL);assert(result==1 && pool.resident==1);
  pool.resident=2;begin(&pool,&thread);
  bk_rfx_stream_cancel_admission(&pool,&cancelled);
  rfx_thread_join(thread,NULL);assert(result==-1 && pool.resident==2);
  assert(bk_rfx_stream_wait_available(&pool,&cancelled)==-1);
  // A new producer may reuse the CPU pool after the old token is cancelled.
  int next_cancelled=0; pool.resident=1;
  assert(bk_rfx_stream_wait_available(&pool,&next_cancelled)==1);
  rfx_cond_destroy(&pool.available);rfx_mutex_destroy(&pool.mutex);
  return 0;
}

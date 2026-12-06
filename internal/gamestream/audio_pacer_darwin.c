//go:build darwin && cgo

#include "audio_pacer_darwin.h"
#include <pthread.h>
#include <pthread/qos.h>
#include <mach/mach.h>
#include <mach/mach_time.h>
#include <mach/thread_policy.h>
#include <sys/socket.h>
#include <netinet/in.h>
#include <unistd.h>
#include <errno.h>
#include <stdlib.h>
#include <string.h>

#define AUDIO_QUEUE_SIZE 256
#define AUDIO_PACKET_SIZE 4096
typedef struct {
    uint8_t bytes[AUDIO_PACKET_SIZE];
    int size, media;
 unsigned int generation;
    uint64_t deadline;
    struct sockaddr_storage peer;
    socklen_t peer_size;
} audio_packet;
struct ak_audio_pacer {
    pthread_t thread;
    pthread_mutex_t mutex;
    pthread_cond_t changed;
    int fd, family, stopped, error, head, count, queued_media;
 unsigned int generation;
    uint64_t period, deadline, last_send, last_attempt, min_interval;
    mach_timebase_info_data_t scale;
    ak_audio_stats stats;
    audio_packet queue[AUDIO_QUEUE_SIZE];
};
static double audio_ms(ak_audio_pacer *p, uint64_t ticks) {
    return (double)ticks*p->scale.numer/p->scale.denom/1000000.0;
}
static void *audio_sender(void *opaque) {
    ak_audio_pacer *p=opaque;
    pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE,0);
    struct thread_time_constraint_policy policy={
        (uint32_t)p->period,
        (uint32_t)((uint64_t)1000000*p->scale.denom/p->scale.numer),
        (uint32_t)((uint64_t)2000000*p->scale.denom/p->scale.numer),TRUE
    };
    thread_policy_set(pthread_mach_thread_np(pthread_self()),THREAD_TIME_CONSTRAINT_POLICY,
                      (thread_policy_t)&policy,THREAD_TIME_CONSTRAINT_POLICY_COUNT);
    for (;;) {
        pthread_mutex_lock(&p->mutex);
        while (!p->count && !p->stopped) pthread_cond_wait(&p->changed,&p->mutex);
        if (p->stopped) {pthread_mutex_unlock(&p->mutex);break;}
        audio_packet packet=p->queue[p->head];
        p->head=(p->head+1)%AUDIO_QUEUE_SIZE;
        p->count--;
        pthread_cond_broadcast(&p->changed);
        pthread_mutex_unlock(&p->mutex);
        // This deadline and sendto execute entirely outside the Go scheduler.
        uint64_t deadline=packet.deadline;
        if (packet.media && p->last_attempt && deadline<p->last_attempt+p->min_interval)
            deadline=p->last_attempt+p->min_interval;
        while (mach_absolute_time()<deadline) mach_wait_until(deadline);
        pthread_mutex_lock(&p->mutex);
        int stopped=p->stopped;
 int stale=packet.generation!=p->generation;
        pthread_mutex_unlock(&p->mutex);
        if (stopped) break;
 if (stale) continue;
        // Do not hold stale audio or block the producer behind socket congestion.
        // Each queued datagram gets one attempt; later media retains its deadline.
        ssize_t size=sendto(p->fd,packet.bytes,packet.size,0,(struct sockaddr *)&packet.peer,packet.peer_size);
        int error=size<0?errno:0;
        int temporary=error==EAGAIN || error==EWOULDBLOCK || error==EINTR || error==ENOBUFS;
        uint64_t now=mach_absolute_time();
        if (packet.media) p->last_attempt=now;
        pthread_mutex_lock(&p->mutex);
        // Reset may have replaced the queue while this datagram was in flight.
        if (packet.media && packet.generation==p->generation) p->queued_media--;
        if (temporary) p->stats.dropped++;
        else if (error) {p->error=error;p->stopped=1;}
        else {
            p->stats.bytes+=(uint64_t)size;
            if (packet.media) {
                if (p->last_send) {
                    double gap=audio_ms(p,now-p->last_send);
                    if (gap>p->stats.max_gap_ms) p->stats.max_gap_ms=gap;
                }
                if (now>packet.deadline) {
                    double late=audio_ms(p,now-packet.deadline);
                    if (late>p->stats.max_late_ms) p->stats.max_late_ms=late;
                }
                p->last_send=now;p->stats.opus++;
            } else p->stats.fec++;
        }
        pthread_cond_broadcast(&p->changed);
        pthread_mutex_unlock(&p->mutex);
        if (error && !temporary) break;
    }
    return NULL;
}
ak_audio_pacer *ak_audio_open(int fd,int duration_ms) {
    ak_audio_pacer *p=calloc(1,sizeof(*p));
    if (!p) return NULL;
    p->fd=dup(fd);
    if (p->fd<0) {free(p);return NULL;}
    struct sockaddr_storage local;
    socklen_t local_size=sizeof(local);
    if (getsockname(p->fd,(struct sockaddr *)&local,&local_size)) {close(p->fd);free(p);return NULL;}
    p->family=local.ss_family;
    mach_timebase_info(&p->scale);
    p->period=(uint64_t)duration_ms*1000000*p->scale.denom/p->scale.numer;
    p->min_interval=(uint64_t)1000000*p->scale.denom/p->scale.numer;
    pthread_mutex_init(&p->mutex,NULL);
    pthread_cond_init(&p->changed,NULL);
    if (pthread_create(&p->thread,NULL,audio_sender,p)) {
        pthread_cond_destroy(&p->changed);pthread_mutex_destroy(&p->mutex);close(p->fd);free(p);return NULL;
    }
    return p;
}
int ak_audio_send(ak_audio_pacer *p,const void *data,int size,const uint8_t *ip,int port,unsigned int scope) {
    if (size<12 || size>AUDIO_PACKET_SIZE) return EINVAL;
    pthread_mutex_lock(&p->mutex);
    while (p->count==AUDIO_QUEUE_SIZE && !p->stopped) pthread_cond_wait(&p->changed,&p->mutex);
    if (p->stopped) {int error=p->error?p->error:ECANCELED;pthread_mutex_unlock(&p->mutex);return error;}
    audio_packet *packet=&p->queue[(p->head+p->count)%AUDIO_QUEUE_SIZE];
    packet->generation=p->generation;
 memcpy(packet->bytes,data,size);packet->size=size;packet->media=(((const uint8_t *)data)[1]&127)==97;
    if (!p->deadline) p->deadline=mach_absolute_time()+(uint64_t)350000000*p->scale.denom/p->scale.numer;
    else if (packet->media) p->deadline+=p->period;
    packet->deadline=p->deadline;
    memset(&packet->peer,0,sizeof(packet->peer));
    if (p->family==AF_INET6) {
        struct sockaddr_in6 *peer=(struct sockaddr_in6 *)&packet->peer;
        peer->sin6_len=sizeof(*peer);peer->sin6_family=AF_INET6;peer->sin6_port=htons((uint16_t)port);
        memcpy(&peer->sin6_addr,ip,16);peer->sin6_scope_id=scope;
        packet->peer_size=sizeof(*peer);
    } else {
        struct sockaddr_in *peer=(struct sockaddr_in *)&packet->peer;
        peer->sin_len=sizeof(*peer);peer->sin_family=AF_INET;peer->sin_port=htons((uint16_t)port);
        memcpy(&peer->sin_addr,ip+12,4);packet->peer_size=sizeof(*peer);
    }
    if (packet->media) p->queued_media++;
    p->count++;pthread_cond_broadcast(&p->changed);pthread_mutex_unlock(&p->mutex);
    return 0;
}
void ak_audio_rebase(ak_audio_pacer *p) {
 pthread_mutex_lock(&p->mutex);
 uint64_t base=mach_absolute_time()+(uint64_t)350000000*p->scale.denom/p->scale.numer;
 if (p->deadline<base) p->deadline=base-p->period;
 pthread_mutex_unlock(&p->mutex);
}
int ak_audio_reset(ak_audio_pacer *p) {
 pthread_mutex_lock(&p->mutex);
 int dropped=p->queued_media;
 p->generation++;p->head=0;p->count=0;p->queued_media=0;p->deadline=0;
 pthread_cond_broadcast(&p->changed);pthread_mutex_unlock(&p->mutex);
 return dropped;
}
ak_audio_stats ak_audio_snapshot(ak_audio_pacer *p) {
    pthread_mutex_lock(&p->mutex);
    ak_audio_stats stats=p->stats;stats.queued=p->queued_media;stats.error=p->error;
    memset(&p->stats,0,sizeof(p->stats));
    pthread_mutex_unlock(&p->mutex);return stats;
}
void ak_audio_close(ak_audio_pacer *p) {
    pthread_mutex_lock(&p->mutex);p->stopped=1;pthread_cond_broadcast(&p->changed);pthread_mutex_unlock(&p->mutex);
    pthread_join(p->thread,NULL);close(p->fd);
    pthread_cond_destroy(&p->changed);pthread_mutex_destroy(&p->mutex);free(p);
}

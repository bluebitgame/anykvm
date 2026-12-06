// Run the actual native sender deterministically; only OS calls are substituted.
#include "audio_pacer_platform.h"
#include "audio_pacer_darwin.c"

#define CHECK(c) do { if (!(c)) { fprintf(stderr, "line %d: %s\n", __LINE__, #c); exit(1); } } while (0)
static ak_audio_pacer *active;
static uint64_t now;
static int errors_by_sequence[256], attempts[256], sent[256], total_attempts;
static uint64_t attempted_at[256];
static int reset_on_send, reset_on_wait, cancel_on_send;

static void enqueue(int sequence, int media) {
    uint8_t packet[12] = {0x80, 0};
    uint8_t ip[16] = {0};
    packet[1] = media ? 97 : 127;
    packet[2] = (uint8_t)sequence;
    CHECK(ak_audio_send(active, packet, sizeof(packet), ip, 12345, 0) == 0);
}
static void init(ak_audio_pacer *p) {
    memset(p, 0, sizeof(*p));
    memset(errors_by_sequence, 0, sizeof(errors_by_sequence));
    memset(attempts, 0, sizeof(attempts));
    memset(sent, 0, sizeof(sent));
    memset(attempted_at, 0, sizeof(attempted_at));
    active = p; now = 1000000000; total_attempts = 0;
    reset_on_send = reset_on_wait = cancel_on_send = 0;
    p->fd = 3; p->family = AF_INET;
    p->scale.numer = p->scale.denom = 1;
    p->period = 5000000; p->min_interval = 1000000;
}
uint64_t mach_absolute_time(void) {
    // A later OS call may clobber errno. The sender must capture it immediately.
    errno = EINVAL;
    return now;
}
int mach_wait_until(uint64_t deadline) {
    CHECK(deadline >= now);
    now = deadline;
    if (reset_on_wait) {
        reset_on_wait = 0;
        CHECK(ak_audio_reset(active) == 2);
        enqueue(7, 1);
    }
    return 0;
}
int pthread_cond_wait(pthread_cond_t *c, pthread_mutex_t *m) {
    (void)c; (void)m;
    // The test ends an idle worker explicitly; a producer wait would deadlock.
    CHECK(active->count == 0);
    active->stopped = 1;
    return 0;
}
ssize_t fixture_sendto(int fd, const void *data, size_t size, int flags, const struct sockaddr *peer, socklen_t peer_size) {
    (void)fd; (void)flags; (void)peer; (void)peer_size;
    const uint8_t *packet = data;
    CHECK(size == 12 && packet[0] == 0x80);
    int sequence = packet[2];
    CHECK(++attempts[sequence] == 1); // Never retry a stale datagram, even on EINTR.
    attempted_at[sequence] = now;
    total_attempts++;
    if (reset_on_send) {
        reset_on_send = 0;
        CHECK(ak_audio_reset(active) == 2);
        enqueue(7, 1);
    }
    if (cancel_on_send) active->stopped = 1;
    if (errors_by_sequence[sequence]) {
        errno = errors_by_sequence[sequence];
        return -1;
    }
    sent[sequence]++;
    return (ssize_t)size;
}
int fixture_getsockname(int fd, struct sockaddr *a, socklen_t *n) { (void)fd; (void)n; a->sa_family = AF_INET; return 0; }
int fixture_dup(int fd) { return fd; }
int fixture_close(int fd) { (void)fd; return 0; }

static void temporary_failure(int error) {
    static ak_audio_pacer p; init(&p);
    enqueue(0, 1); enqueue(1, 1); enqueue(2, 0); enqueue(3, 1); enqueue(4, 0);
    errors_by_sequence[0] = errors_by_sequence[2] = error;
    audio_sender(&p);
    CHECK(total_attempts == 5 && sent[1] && sent[3] && sent[4]);
    CHECK(!p.error && !p.count && !p.queued_media);
    CHECK(p.stats.opus == 2 && p.stats.fec == 1 && p.stats.bytes == 36 && p.stats.dropped == 2);
    ak_audio_stats stats = ak_audio_snapshot(&p);
    CHECK(stats.dropped == 2 && !stats.queued && !stats.error);
    CHECK(ak_audio_snapshot(&p).dropped == 0);
}
static void repeated_congestion(void) {
    static ak_audio_pacer p; init(&p);
    for (int i = 0; i < 8; i++) {
        enqueue(i, 1);
        errors_by_sequence[i] = ENOBUFS;
        p.queue[i].deadline = now; // Already overdue: still pace failed attempts.
    }
    audio_sender(&p);
    CHECK(total_attempts == 8 && p.stats.dropped == 8 && !p.error && !p.queued_media);
    for (int i = 1; i < 8; i++) CHECK(attempted_at[i] - attempted_at[i-1] >= p.min_interval);
}
static void reset_during_send(void) {
    static ak_audio_pacer p; init(&p);
    enqueue(0, 1); enqueue(1, 1);
    reset_on_send = 1; errors_by_sequence[0] = ENOBUFS;
    audio_sender(&p);
    CHECK(total_attempts == 2 && sent[7] && !attempts[1]);
    CHECK(!p.queued_media && p.stats.dropped == 1 && p.stats.opus == 1 && !p.error);
}
static void reset_during_wait(void) {
    static ak_audio_pacer p; init(&p);
    enqueue(0, 1); enqueue(1, 1); reset_on_wait = 1;
    audio_sender(&p);
    CHECK(total_attempts == 1 && sent[7] && !p.queued_media && !p.error);
}
static void permanent_failure(void) {
    static ak_audio_pacer p; init(&p);
    enqueue(0, 1); enqueue(1, 1); errors_by_sequence[0] = EACCES;
    audio_sender(&p);
    CHECK(total_attempts == 1 && p.stopped && p.error == EACCES && p.count == 1);
    CHECK(p.queued_media == 1 && !p.stats.dropped && !p.stats.bytes);
    CHECK(ak_audio_snapshot(&p).error == EACCES);
    uint8_t packet[12] = {0}, ip[16] = {0};
    CHECK(ak_audio_send(&p, packet, sizeof(packet), ip, 12345, 0) == EACCES);
}
static void cancellation_during_congestion(void) {
    static ak_audio_pacer p; init(&p);
    enqueue(0, 1); enqueue(1, 1); errors_by_sequence[0] = ENOBUFS; cancel_on_send = 1;
    audio_sender(&p);
    CHECK(total_attempts == 1 && p.count == 1 && !p.error && p.stats.dropped == 1);
}
int main(void) {
    temporary_failure(ENOBUFS);
    temporary_failure(EAGAIN);
    temporary_failure(EWOULDBLOCK);
    temporary_failure(EINTR);
    repeated_congestion();
    reset_during_send();
    reset_during_wait();
    permanent_failure();
    cancellation_during_congestion();
    puts("PASS: 9 native audio sender fault scenarios");
    return 0;
}

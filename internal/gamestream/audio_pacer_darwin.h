#ifndef ANYKVM_AUDIO_PACER_H
#define ANYKVM_AUDIO_PACER_H
#include <stdint.h>
typedef struct ak_audio_pacer ak_audio_pacer;
typedef struct {
    uint64_t opus, fec, bytes, queued, dropped;
    double max_gap_ms, max_late_ms;
    int error;
} ak_audio_stats;
ak_audio_pacer *ak_audio_open(int fd, int duration_ms);
int ak_audio_send(ak_audio_pacer *, const void *, int, const uint8_t *, int, unsigned int);
void ak_audio_rebase(ak_audio_pacer *);
int ak_audio_reset(ak_audio_pacer *);
ak_audio_stats ak_audio_snapshot(ak_audio_pacer *);
void ak_audio_close(ak_audio_pacer *);
#endif

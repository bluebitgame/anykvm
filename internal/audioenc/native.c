//go:build cgo

#include "native.h"
#include <stdio.h>
#include <stdlib.h>

struct ak_audio_encoder {
    ak_audio_codec *codec;
    int frames, packet_bytes;
    int16_t pcm[1920];
    uint8_t packet[320];
};

ak_audio_encoder *ak_audio_encoder_open(int duration, const char *directory, char *error, size_t capacity) {
    if (duration != 5 && duration != 10 && duration != 20) {
        snprintf(error, capacity, "Opus requires 5, 10 or 20 ms packets"); return NULL;
    }
    ak_audio_encoder *e = calloc(1, sizeof(*e));
    if (!e) { snprintf(error, capacity, "audio encoder allocation failed"); return NULL; }
    e->frames = duration * 48;
    e->packet_bytes = duration * 16;
    e->codec = ak_audio_codec_open(duration, directory, error, capacity);
    if (!e->codec) { free(e); return NULL; }
    return e;
}

int ak_audio_encoder_encode(ak_audio_encoder *e, const uint8_t *input, size_t bytes,
        const uint8_t **output, size_t *size, char *error, size_t capacity) {
    *output = NULL; *size = 0;
    if (!e || bytes != (size_t)e->frames * 4) {
        snprintf(error, capacity, "invalid stereo 48 kHz PCM packet size"); return 0;
    }
    for (int i = 0; i < e->frames * 2; i++)
        e->pcm[i] = (int16_t)((uint16_t)input[i*2] | (uint16_t)input[i*2+1] << 8);
    int n = ak_audio_codec_encode(e->codec, e->pcm, e->frames, e->packet, e->packet_bytes, error, capacity);
    if (n < 0) return 0;
    if (n && n != e->packet_bytes) {
        snprintf(error, capacity, "Opus CBR packet has %d bytes, expected %d", n, e->packet_bytes); return 0;
    }
    *output = e->packet; *size = (size_t)n;
    return 1;
}

void ak_audio_encoder_close(ak_audio_encoder *e) {
    if (!e) return;
    ak_audio_codec_close(e->codec);
    free(e);
}

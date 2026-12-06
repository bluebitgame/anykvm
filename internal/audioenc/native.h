#ifndef ANYKVM_AUDIO_ENCODER_H
#define ANYKVM_AUDIO_ENCODER_H
#include <stddef.h>
#include <stdint.h>

// Fixed 44.1 kHz -> 48 kHz, stereo S16LE. No runtime rate/channel dispatch.
// The 31-input-sample FIR group delay is 0.703 ms. Zero initialization resets it.
typedef struct {
    int phase, index, started;
    int16_t history[128][2];
} ak_audio_resampler;
size_t ak_audio_resample(ak_audio_resampler *, const uint8_t *, size_t, uint8_t *, size_t);

typedef struct ak_audio_encoder ak_audio_encoder;
ak_audio_encoder *ak_audio_encoder_open(int duration_ms, const char *library_directory, char *, size_t);
int ak_audio_encoder_encode(ak_audio_encoder *, const uint8_t *, size_t, const uint8_t **, size_t *, char *, size_t);
void ak_audio_encoder_close(ak_audio_encoder *);

// Platform backends borrow aligned native stereo samples for one call.
typedef struct ak_audio_codec ak_audio_codec;
ak_audio_codec *ak_audio_codec_open(int, const char *, char *, size_t);
int ak_audio_codec_encode(ak_audio_codec *, const int16_t *, int, uint8_t *, int, char *, size_t);
void ak_audio_codec_close(ak_audio_codec *);
#endif

//go:build cgo

#include "native.h"
#include "resample_coefficients.h"

static int16_t read_s16le(const uint8_t *p) {
    return (int16_t)((uint16_t)p[0] | (uint16_t)p[1] << 8);
}
static void write_s16le(uint8_t *p, double value) {
    int sample = value >= 32767 ? 32767 : value <= -32768 ? -32768 : (int)(value < 0 ? value - 0.5 : value + 0.5);
    p[0] = (uint8_t)sample;
    p[1] = (uint8_t)((uint16_t)sample >> 8);
}

size_t ak_audio_resample(ak_audio_resampler *s, const uint8_t *input, size_t bytes,
        uint8_t *output, size_t capacity) {
    size_t frames = bytes / 4, written = 0;
    // Validate before mutating state. The Go wrapper reserves this upper bound.
    if (bytes % 4 || frames > (SIZE_MAX / 160 - 2) || capacity / 4 < frames * 160 / 147 + 2) return SIZE_MAX;
    for (size_t i = 0; i < frames; i++, input += 4) {
        int16_t left = read_s16le(input), right = read_s16le(input + 2);
        if (!s->started) {
            for (int j = 0; j < 128; j++) {
                s->history[j][0] = left;
                s->history[j][1] = right;
            }
            output[0] = input[0]; output[1] = input[1];
            output[2] = input[2]; output[3] = input[3];
            output += 4; written += 4;
            s->phase = 147; s->started = 1;
            continue;
        }
        s->index = (s->index + 63) & 63;
        s->history[s->index][0] = s->history[s->index + 64][0] = left;
        s->history[s->index][1] = s->history[s->index + 64][1] = right;
        while (s->phase <= 160) {
            const float *coefficients = ak_audio_fir[s->phase];
            const int16_t (*history)[2] = &s->history[s->index];
            double l = 0, r = 0;
            for (int tap = 0; tap < 64; tap++) {
                l += coefficients[tap] * (double)history[tap][0];
                r += coefficients[tap] * (double)history[tap][1];
            }
            write_s16le(output, l); write_s16le(output + 2, r);
            output += 4; written += 4;
            s->phase += 147;
        }
        s->phase -= 160;
    }
    return written;
}

#include "../progressive_native.c"

int main(int argc, char **argv) {
    if (argc != 2) return 2;
    char message[512] = {0};
    rfx_encoder *scalar = bk_rfx_open(message, sizeof(message));
    rfx_encoder *vector = bk_rfx_open(message, sizeof(message));
    if (!scalar || !vector) return 2;
    bk_rfx_disable_simd(scalar);
    if (!bk_rfx_set_simd(vector, atoi(argv[1]))) return 77;
    uint32_t pixels[4096];
    // Exhaust RGB24 with arbitrary alpha. No intermediate precision may change.
    for (uint32_t start = 0; start < (1u << 24); start += 4096) {
        for (unsigned i = 0; i < 4096; ++i) pixels[i] = start + i | ((i * 131u) << 24);
        ict(scalar, (const uint8_t *)pixels, 64, 64, 0, 0);
        ict(vector, (const uint8_t *)pixels, 64, 64, 0, 0);
        if (memcmp(scalar->planes, vector->planes, sizeof(scalar->planes))) return 3;
    }
    // Exercise every vector tail and edge extension without overreading.
    for (unsigned w = 1; w < 64; ++w) {
        for (unsigned h = 1; h < 5; ++h) {
            ict(scalar, (const uint8_t *)pixels, w, h, 0, 0);
            ict(vector, (const uint8_t *)pixels, w, h, 0, 0);
            if (memcmp(scalar->planes, vector->planes, sizeof(scalar->planes))) return 4;
        }
    }
    bk_rfx_close(scalar); bk_rfx_close(vector);
    return 0;
}

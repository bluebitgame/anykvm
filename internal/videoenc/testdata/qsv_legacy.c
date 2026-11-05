#include "../qsv_legacy_core.h"
#include <assert.h>

enum { OK, PARTIAL, CHANGED_QUERY, CHANGED_INIT, POOL_TOO_BIG, BUFFERED, NO_POINT,
       BUSY, SYNC_TIMEOUT, BAD_OFFSET, REORDERED, GROW, GROW_LIMIT, UNKNOWN_TIMESTAMP, HUGE_BUFFER };
static int mode, calls, waits, expected_force;
static uint64_t ticks;
static mfxVideoParam negotiated;
static mfxFrameSurface1 *submitted;

static uint64_t now(void) { return ticks; }
static void pause_tick(void) { ticks += 100; }
static mfxStatus MFX_CDECL query(mfxSession session, mfxVideoParam *in, mfxVideoParam *out) {
    (void)session;
    assert(in->NumExtParam == 0 && !in->ExtParam);
    assert(in->mfx.BRCParamMultiplier == 0);
    assert(out->mfx.CodecId == MFX_CODEC_AVC);
    *out = *in;
    if (mode == CHANGED_QUERY) out->IOPattern = MFX_IOPATTERN_IN_VIDEO_MEMORY;
    return mode == PARTIAL ? MFX_WRN_PARTIAL_ACCELERATION : MFX_ERR_NONE;
}
static mfxStatus MFX_CDECL surfaces(mfxSession session, mfxVideoParam *params, mfxFrameAllocRequest *out) {
    (void)session;
    out->Info = params->mfx.FrameInfo;
    out->NumFrameMin = 2;
    out->NumFrameSuggested = mode == POOL_TOO_BIG ? 128 : 4;
    return MFX_ERR_NONE;
}
static mfxStatus MFX_CDECL initialize(mfxSession session, mfxVideoParam *params) {
    (void)session;
    negotiated = *params;
    if (mode == CHANGED_INIT) negotiated.mfx.GopRefDist = 3;
    return MFX_ERR_NONE;
}
static mfxStatus MFX_CDECL parameters(mfxSession session, mfxVideoParam *out) {
    (void)session;
    *out = negotiated;
    if (mode == GROW_LIMIT) out->mfx.BufferSizeInKB = 20000;
    if (mode == HUGE_BUFFER) out->mfx.BufferSizeInKB = 40000;
    return MFX_ERR_NONE;
}
static mfxStatus MFX_CDECL encode(mfxSession session, mfxEncodeCtrl *control, mfxFrameSurface1 *in,
                                mfxBitstream *out, mfxSyncPoint *point) {
    (void)session;
    ++calls;
    assert(in->Data.MemId == NULL);
    assert(((uintptr_t)in->Data.Y & 31) == 0);
    assert(in->Data.Pitch == 640);
    assert(in->Info.CropW == 638 && in->Info.CropH == 478);
    assert(in->Info.Width == 640 && in->Info.Height == 480);
    assert(in->Data.UV == in->Data.Y + 640 * 480);
    assert(!!(control->FrameType & MFX_FRAMETYPE_IDR) == expected_force);
    for (int y = 0; y < 478; ++y) {
        assert(in->Data.Y[y * 640] == (uint8_t)y);
        assert(in->Data.Y[y * 640 + 637] == (uint8_t)(y + 637));
        assert(in->Data.Y[y * 640 + 638] == 16);
    }
    assert(in->Data.Y[478 * 640] == 16);
    for (int y = 0; y < 239; ++y) {
        assert(in->Data.UV[y * 640] == (uint8_t)(128 + y));
        assert(in->Data.UV[y * 640 + 637] == (uint8_t)(128 + y + 637));
        assert(in->Data.UV[y * 640 + 638] == 128);
    }
    assert(in->Data.UV[239 * 640] == 128);
    if (mode == BUSY) return MFX_WRN_DEVICE_BUSY;
    if (mode == BUFFERED) { in->Data.Locked = 1; return MFX_ERR_MORE_DATA; }
    if (mode == NO_POINT) return MFX_ERR_NONE;
    if (mode == GROW && calls < 3) return MFX_ERR_NOT_ENOUGH_BUFFER;
    if (mode == GROW_LIMIT && out->MaxLength < BK_QSV_LEGACY_LIMIT) return MFX_ERR_NOT_ENOUGH_BUFFER;
    submitted = in;
    in->Data.Locked = 1;
    *point = (mfxSyncPoint)(uintptr_t)1;
    if (mode != UNKNOWN_TIMESTAMP)
        out->TimeStamp = mode == REORDERED ? in->Data.TimeStamp + 1 : in->Data.TimeStamp;
    out->DataLength = 5;
    out->DataOffset = mode == BAD_OFFSET ? out->MaxLength : 2;
    if (mode != BAD_OFFSET) memcpy(out->Data + out->DataOffset, "h264!", 5);
    return MFX_ERR_NONE;
}
static mfxStatus MFX_CDECL sync_frame(mfxSession session, mfxSyncPoint point, mfxU32 wait) {
    (void)session;
    assert(point && wait == 100);
    ++waits;
    ticks += 100;
    if (mode == SYNC_TIMEOUT || waits < 3) return MFX_WRN_IN_EXECUTION;
    submitted->Data.Locked = 0;
    return MFX_ERR_NONE;
}
static bk_qsv_legacy_core make_core(void) {
    bk_qsv_legacy_core e = {0};
    e.query = query;
    e.query_surfaces = surfaces;
    e.initialize = initialize;
    e.parameters = parameters;
    e.encode = encode;
    e.sync = sync_frame;
    e.now = now;
    e.pause = pause_tick;
    calls = waits = 0;
    ticks = 0;
    expected_force = 1;
    return e;
}
int main(void) {
    char error[512];
    uint8_t *pixels = malloc(638 * 478 * 3 / 2);
    assert(pixels);
    for (int y = 0; y < 478; ++y)
        for (int x = 0; x < 638; ++x) pixels[y * 638 + x] = (uint8_t)(x + y);
    for (int y = 0; y < 239; ++y)
        for (int x = 0; x < 638; ++x) pixels[638 * 478 + y * 638 + x] = (uint8_t)(128 + x + y);
    mode = OK;
    bk_qsv_legacy_core e = make_core();
    assert(bk_qsv_legacy_configure(&e, 638, 478, 30000, 1001, 2000, error, sizeof(error)) == 0);
    assert(e.count == 4 && e.initialized);
    for (unsigned n = 0; n < 12; ++n) {
        expected_force = n == 0 || n == 6;
        assert(bk_qsv_legacy_submit(&e, pixels, expected_force, error, sizeof(error)) == 0);
        assert(e.bitstream.TimeStamp == (uint64_t)n * 3003);
        assert(e.bitstream.DataLength == 5 && !memcmp(e.bitstream.Data + e.bitstream.DataOffset, "h264!", 5));
    }
    // A retained surface is skipped; its data cannot be overwritten.
    e.surfaces[0].surface.Data.Locked = 1;
    expected_force = 0;
    assert(bk_qsv_legacy_submit(&e, pixels, 0, error, sizeof(error)) == 0);
    assert(submitted == &e.surfaces[1].surface);
    for (unsigned n = 0; n < e.count; ++n) e.surfaces[n].surface.Data.Locked = 1;
    assert(bk_qsv_legacy_submit(&e, pixels, 0, error, sizeof(error)) < 0);
    bk_qsv_legacy_buffers_close(&e);
    for (mode = PARTIAL; mode <= POOL_TOO_BIG; ++mode) {
        e = make_core();
        assert(bk_qsv_legacy_configure(&e, 638, 478, 30000, 1001, 2000, error, sizeof(error)) < 0);
        bk_qsv_legacy_buffers_close(&e);
    }
    for (mode = BUFFERED; mode <= GROW_LIMIT; ++mode) {
        e = make_core();
        assert(bk_qsv_legacy_configure(&e, 638, 478, 30000, 1001, 2000, error, sizeof(error)) == 0);
        int result = bk_qsv_legacy_submit(&e, pixels, 1, error, sizeof(error));
        assert(mode >= GROW ? result == 0 : result < 0);
        if (mode == GROW) assert(e.bitstream.MaxLength == 4 * 1024 * 1024 && calls == 3);
        if (mode == GROW_LIMIT) assert(e.bitstream.MaxLength == BK_QSV_LEGACY_LIMIT && calls == 2);
        if (mode == BUSY || mode == SYNC_TIMEOUT) assert(ticks >= 5000 && ticks <= 5100);
        bk_qsv_legacy_buffers_close(&e);
    }
    mode = HUGE_BUFFER;
    e = make_core();
    assert(bk_qsv_legacy_configure(&e, 638, 478, 30000, 1001, 2000, error, sizeof(error)) < 0);
    bk_qsv_legacy_buffers_close(&e);
    mode = UNKNOWN_TIMESTAMP;
    e = make_core();
    assert(bk_qsv_legacy_configure(&e, 638, 478, 30000, 1001, 2000, error, sizeof(error)) == 0);
    for (int n = 0; n < 2; ++n) {
        assert(bk_qsv_legacy_submit(&e, pixels, 1, error, sizeof(error)) == 0);
        assert(e.bitstream.TimeStamp == (mfxU64)MFX_TIMESTAMP_UNKNOWN);
    }
    bk_qsv_legacy_buffers_close(&e);
    mode = OK;
    e = make_core();
    assert(bk_qsv_legacy_configure(&e, 637, 478, 30, 1, 2000, error, sizeof(error)) < 0);
    assert(bk_qsv_legacy_configure(&e, 638, 478, 30, 1, 65536, error, sizeof(error)) < 0);
    free(pixels);
    puts("Legacy QSV negotiation, aligned NV12, ownership, IDR, timestamps and failure handling passed");
    return 0;
}

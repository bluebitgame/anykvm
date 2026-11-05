#ifndef BK_QSV_LEGACY_CORE_H
#define BK_QSV_LEGACY_CORE_H

#include "third_party/vpl/mfxvideo.h"
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// API 1.0 H.264 with system-memory NV12 input. Keep this core independent of
// Direct3D and Windows so driver negotiation and buffer ownership are testable.
#define BK_QSV_LEGACY_LIMIT (32u * 1024u * 1024u)
#define BK_QSV_LEGACY_SURFACES 16
typedef struct {
    mfxFrameSurface1 surface;
    void *allocation;
} bk_qsv_legacy_surface;

typedef struct {
    mfxSession session;
    mfxStatus(MFX_CDECL *query)(mfxSession, mfxVideoParam *, mfxVideoParam *);
    mfxStatus(MFX_CDECL *query_surfaces)(mfxSession, mfxVideoParam *, mfxFrameAllocRequest *);
    mfxStatus(MFX_CDECL *initialize)(mfxSession, mfxVideoParam *);
    mfxStatus(MFX_CDECL *parameters)(mfxSession, mfxVideoParam *);
    mfxStatus(MFX_CDECL *encode)(mfxSession, mfxEncodeCtrl *, mfxFrameSurface1 *, mfxBitstream *, mfxSyncPoint *);
    mfxStatus(MFX_CDECL *sync)(mfxSession, mfxSyncPoint, mfxU32);
    uint64_t (*now)(void);
    void (*pause)(void);
    bk_qsv_legacy_surface surfaces[BK_QSV_LEGACY_SURFACES];
    unsigned count;
    mfxBitstream bitstream;
    uint64_t frame, clock, remainder;
    int width, height, num, den;
    int initialized;
} bk_qsv_legacy_core;

static int bk_qsv_legacy_status(mfxStatus status, const char *operation, char *error, size_t capacity) {
    if (status >= 0 && status != MFX_WRN_PARTIAL_ACCELERATION)
        return 0;
    snprintf(error, capacity, "legacy QSV %s failed (status %d)", operation, status);
    return -1;
}

static int bk_qsv_legacy_parameters_valid(const mfxVideoParam *p, int width, int height, int num, int den) {
    const mfxFrameInfo *i = &p->mfx.FrameInfo;
    return p->IOPattern == MFX_IOPATTERN_IN_SYSTEM_MEMORY && p->AsyncDepth == 1 &&
           p->mfx.CodecId == MFX_CODEC_AVC && p->mfx.GopRefDist == 1 &&
           p->mfx.RateControlMethod == MFX_RATECONTROL_CBR && i->FourCC == MFX_FOURCC_NV12 &&
           i->ChromaFormat == MFX_CHROMAFORMAT_YUV420 && i->PicStruct == MFX_PICSTRUCT_PROGRESSIVE &&
           i->Width >= width && i->Height >= height && i->Width <= 8192 && i->Height <= 8192 &&
           !(i->Width & 15) && !(i->Height & 15) && !i->CropX && !i->CropY &&
           i->CropW == width && i->CropH == height &&
           i->FrameRateExtN && i->FrameRateExtD &&
           (uint64_t)i->FrameRateExtN * den == (uint64_t)i->FrameRateExtD * num;
}

// The owner must close the encoder/session before releasing any surface that
// the runtime may still have locked after a failed submission or timeout.
static void bk_qsv_legacy_buffers_close(bk_qsv_legacy_core *e) {
    for (unsigned n = 0; n < e->count; ++n)
        free(e->surfaces[n].allocation);
    free(e->bitstream.Data);
    memset(e->surfaces, 0, sizeof(e->surfaces));
    memset(&e->bitstream, 0, sizeof(e->bitstream));
    e->count = 0;
}

static int bk_qsv_legacy_configure(bk_qsv_legacy_core *e, int width, int height, int num, int den,
                                 int bitrate, char *error, size_t capacity) {
    if (width < 2 || height < 2 || width > 8192 || height > 8192 || (width | height) & 1 ||
        num <= 0 || den <= 0 || bitrate <= 0 || bitrate > 65535) {
        snprintf(error, capacity, "legacy QSV requires even dimensions and a bitrate of 1..65535 kbps");
        return -1;
    }
    mfxVideoParam requested = {0}, params = {0};
    requested.AsyncDepth = 1;
    requested.IOPattern = MFX_IOPATTERN_IN_SYSTEM_MEMORY;
    requested.mfx.CodecId = MFX_CODEC_AVC;
    requested.mfx.CodecProfile = MFX_PROFILE_AVC_BASELINE;
    requested.mfx.TargetUsage = MFX_TARGETUSAGE_BEST_SPEED;
    requested.mfx.GopPicSize = (mfxU16)(((uint64_t)num * 2 + den - 1) / den);
    requested.mfx.GopRefDist = 1;
    requested.mfx.GopOptFlag = MFX_GOP_CLOSED;
    requested.mfx.RateControlMethod = MFX_RATECONTROL_CBR;
    requested.mfx.TargetKbps = requested.mfx.MaxKbps = (mfxU16)bitrate;
    mfxFrameInfo *info = &requested.mfx.FrameInfo;
    info->FourCC = MFX_FOURCC_NV12;
    info->ChromaFormat = MFX_CHROMAFORMAT_YUV420;
    info->PicStruct = MFX_PICSTRUCT_PROGRESSIVE;
    info->Width = (mfxU16)((width + 15) & ~15);
    info->Height = (mfxU16)((height + 15) & ~15);
    info->CropW = (mfxU16)width;
    info->CropH = (mfxU16)height;
    info->FrameRateExtN = (mfxU32)num;
    info->FrameRateExtD = (mfxU32)den;
    // Newer CodingOption2/3 and BRCParamMultiplier are intentionally omitted.
    // Basic GOP/CBR/NV12 fields are enough for the API 1.0 implementation.
    params = requested; // Query requires CodecId in the output structure too.
    if (bk_qsv_legacy_status(e->query(e->session, &requested, &params), "Query", error, capacity))
        return -1;
    if (!bk_qsv_legacy_parameters_valid(&params, width, height, num, den)) {
        snprintf(error, capacity, "legacy QSV cannot provide low-delay system-memory H.264");
        return -1;
    }
    mfxFrameAllocRequest allocation = {0};
    if (bk_qsv_legacy_status(e->query_surfaces(e->session, &params, &allocation), "QueryIOSurf", error, capacity))
        return -1;
    unsigned count = allocation.NumFrameSuggested;
    if (!count || count < allocation.NumFrameMin || count > BK_QSV_LEGACY_SURFACES) {
        snprintf(error, capacity, "legacy QSV requested an unsupported surface pool (%u/%u)",
                 count, allocation.NumFrameMin);
        return -1;
    }
    if (bk_qsv_legacy_status(e->initialize(e->session, &params), "Init", error, capacity))
        return -1;
    e->initialized = 1;
    if (bk_qsv_legacy_status(e->parameters(e->session, &params), "GetVideoParam", error, capacity))
        return -1;
    if (!bk_qsv_legacy_parameters_valid(&params, width, height, num, den)) {
        snprintf(error, capacity, "legacy QSV changed the negotiated H.264 input or latency settings");
        return -1;
    }
    unsigned pitch = (params.mfx.FrameInfo.Width + 31u) & ~31u;
    size_t ybytes = (size_t)pitch * params.mfx.FrameInfo.Height;
    size_t bytes = ybytes + ybytes / 2;
    if (bytes > BK_QSV_LEGACY_LIMIT || bytes * count > 128u * 1024u * 1024u) {
        snprintf(error, capacity, "legacy QSV input surface pool exceeds the memory limit");
        return -1;
    }
    e->count = count;
    for (unsigned n = 0; n < count; ++n) {
        bk_qsv_legacy_surface *s = &e->surfaces[n];
        s->allocation = malloc(bytes + 31);
        if (!s->allocation) {
            snprintf(error, capacity, "legacy QSV surface allocation failed");
            return -1;
        }
        uint8_t *pixels = (uint8_t *)(((uintptr_t)s->allocation + 31) & ~(uintptr_t)31);
        memset(pixels, 16, ybytes);
        memset(pixels + ybytes, 128, bytes - ybytes);
        s->surface.Info = params.mfx.FrameInfo;
        s->surface.Data.Y = pixels;
        s->surface.Data.UV = pixels + ybytes;
        s->surface.Data.Pitch = (mfxU16)pitch;
    }
    size_t maximum = (size_t)params.mfx.BufferSizeInKB * 1024;
    if (maximum > BK_QSV_LEGACY_LIMIT) {
        snprintf(error, capacity, "legacy QSV bitstream requirement exceeds the memory limit");
        return -1;
    }
    e->bitstream.MaxLength = maximum > 1024 * 1024 ? (mfxU32)maximum : 1024 * 1024;
    e->bitstream.Data = malloc(e->bitstream.MaxLength);
    if (!e->bitstream.Data) {
        snprintf(error, capacity, "legacy QSV bitstream allocation failed");
        return -1;
    }
    e->width = width;
    e->height = height;
    e->num = num;
    e->den = den;
    return 0;
}

static int bk_qsv_legacy_submit(bk_qsv_legacy_core *e, const uint8_t *pixels, int force,
                              char *error, size_t capacity) {
    mfxFrameSurface1 *surface = NULL;
    for (unsigned n = 0; n < e->count; ++n) {
        if (!e->surfaces[n].surface.Data.Locked) {
            surface = &e->surfaces[n].surface;
            break;
        }
    }
    if (!surface) {
        snprintf(error, capacity, "legacy QSV retained every input surface");
        return -1;
    }
    for (int y = 0; y < e->height; ++y)
        memcpy(surface->Data.Y + (size_t)y * surface->Data.Pitch,
               pixels + (size_t)y * e->width, e->width);
    pixels += (size_t)e->width * e->height;
    for (int y = 0; y < e->height / 2; ++y)
        memcpy(surface->Data.UV + (size_t)y * surface->Data.Pitch,
               pixels + (size_t)y * e->width, e->width);
    surface->Data.FrameOrder = (mfxU32)e->frame;
    surface->Data.TimeStamp = e->clock;
    mfxEncodeCtrl control = {0};
    if (force)
        control.FrameType = MFX_FRAMETYPE_I | MFX_FRAMETYPE_IDR | MFX_FRAMETYPE_REF;
    uint64_t deadline = e->now() + 5000;
    mfxSyncPoint point = NULL;
    mfxStatus status;
    for (;;) {
        e->bitstream.DataOffset = e->bitstream.DataLength = 0;
        e->bitstream.TimeStamp = (mfxU64)MFX_TIMESTAMP_UNKNOWN;
        point = NULL;
        status = e->encode(e->session, &control, surface, &e->bitstream, &point);
        if (status == MFX_ERR_NOT_ENOUGH_BUFFER && !point && e->bitstream.MaxLength < BK_QSV_LEGACY_LIMIT) {
            unsigned length = e->bitstream.MaxLength * 2;
            if (length > BK_QSV_LEGACY_LIMIT) length = BK_QSV_LEGACY_LIMIT;
            uint8_t *larger = realloc(e->bitstream.Data, length);
            if (!larger) {
                snprintf(error, capacity, "legacy QSV bitstream growth failed");
                return -1;
            }
            e->bitstream.Data = larger;
            e->bitstream.MaxLength = length;
            continue;
        }
        if (status != MFX_WRN_DEVICE_BUSY || point)
            break;
        if (e->now() >= deadline) {
            snprintf(error, capacity, "legacy QSV submission timed out");
            return -1;
        }
        e->pause();
    }
    if (status == MFX_ERR_MORE_DATA || (status >= 0 && !point)) {
        // This synchronous interface cannot relabel a previous picture as the
        // caller's forced IDR. Reject buffering instead of returning stale video
        // or flushing the encoder between pictures. Session close releases locks.
        snprintf(error, capacity, "legacy QSV buffered H.264 despite AsyncDepth=1 and no B frames");
        return -1;
    }
    if (bk_qsv_legacy_status(status, "EncodeFrameAsync", error, capacity))
        return -1;
    do {
        status = e->sync(e->session, point, 100);
    } while (status == MFX_WRN_IN_EXECUTION && e->now() < deadline);
    if (status != MFX_ERR_NONE) {
        snprintf(error, capacity, "legacy QSV synchronization failed or timed out (status %d)", status);
        return -1;
    }
    if (!e->bitstream.DataLength || e->bitstream.DataOffset > e->bitstream.MaxLength ||
        e->bitstream.DataLength > e->bitstream.MaxLength - e->bitstream.DataOffset ||
        (e->bitstream.TimeStamp != (mfxU64)MFX_TIMESTAMP_UNKNOWN && e->bitstream.TimeStamp != surface->Data.TimeStamp)) {
        snprintf(error, capacity, "legacy QSV returned an invalid or reordered H.264 bitstream");
        return -1;
    }
    ++e->frame;
    e->remainder += (uint64_t)90000 * e->den;
    e->clock += e->remainder / e->num;
    e->remainder %= e->num;
    return 0;
}

#endif

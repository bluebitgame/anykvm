#ifndef ANYKVM_VT_SESSION_DARWIN_H
#define ANYKVM_VT_SESSION_DARWIN_H

// Returned even when creation fails, so Go can log the parameters at info level.
typedef struct {
    char diagnostics[512];
    int low_latency;
} bk_vt_creation_info;

#ifdef __OBJC__
#import <VideoToolbox/VideoToolbox.h>
#include <stdio.h>
#include <string.h>

static inline OSStatus bk_vt_create_hardware_session(
    int width, int height, CMVideoCodecType codec, OSType pixelFormat, BOOL lowLatency,
    VTCompressionOutputCallback callback, void *context, VTCompressionSessionRef *session,
    bk_vt_creation_info *info) {
    *info = (bk_vt_creation_info){0};
    info->low_latency = codec == kCMVideoCodecType_H264 && lowLatency;
    NSMutableDictionary *spec = [NSMutableDictionary dictionaryWithObject:@YES forKey:
        (id)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder];
    if (info->low_latency)
        spec[(id)kVTVideoEncoderSpecification_EnableLowLatencyRateControl] = @YES;
    NSDictionary *attrs = @{
        (id)kCVPixelBufferPixelFormatTypeKey : @(pixelFormat),
        (id)kCVPixelBufferIOSurfacePropertiesKey : @{}
    };
    for (;;) {
        *session = NULL;
        OSStatus status = VTCompressionSessionCreate(NULL, width, height, codec,
            (CFDictionaryRef)spec, (CFDictionaryRef)attrs, NULL, callback, context, session);
        size_t used = strlen(info->diagnostics);
        snprintf(info->diagnostics + used, sizeof(info->diagnostics) - used,
            "%sVideoToolbox create codec=%s size=%dx%d pixfmt=%c%c%c%c(0x%08x) lowdelay=%s status=%d",
            used ? "; consider disabling 'Low latency' in Settings > General > Encoder "
                   "(low_latency_encoding: false); retrying without low-latency rate control: " : "",
            codec == kCMVideoCodecType_H264 ? "h264" : "hevc", width, height,
            (int)((pixelFormat >> 24) & 255), (int)((pixelFormat >> 16) & 255),
            (int)((pixelFormat >> 8) & 255), (int)(pixelFormat & 255), (unsigned)pixelFormat,
            info->low_latency ? "true" : "false", (int)status);
        if (status && *session) {
            VTCompressionSessionInvalidate(*session);
            CFRelease(*session);
            *session = NULL;
        }
        // Some Intel/AMD encoders reject LLRC while ordinary hardware H.264
        // works. Retry only this creation error, and keep hardware mandatory.
        // Clearing the actual mode also bounds this to one retry.
        if (status != kVTParameterErr || !info->low_latency)
            return status;
        info->low_latency = 0;
        [spec removeObjectForKey:(id)kVTVideoEncoderSpecification_EnableLowLatencyRateControl];
    }
}
#endif
#endif

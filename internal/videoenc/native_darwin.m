//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <VideoToolbox/VideoToolbox.h>
#include "native.h"
#include "reference_darwin.h"
#include "annexb_darwin.h"
#include "pixeltransfer_darwin.h"

struct bk_encoder {
    VTCompressionSessionRef session;
    VTPixelTransferSessionRef transfer;
    int w, h, fps_num, fps_den, hevc, status, inFlight, limit;
    OSType pixelFormat;
    BOOL fullRange;
    int64_t frame;
    NSLock *lock;
    NSMutableArray *output;
    NSMutableDictionary *pixels; // explicit retains, keyed by submission ID
    dispatch_queue_t worker;
    BOOL closed, busy;
    uint64_t completedWithoutFlush, forcedFlushes;
};

static void encoded(void *opaque, void *source, OSStatus status, VTEncodeInfoFlags flags,
                    CMSampleBufferRef sample) {
    @autoreleasepool {
        bk_encoder *e = opaque;
        NSNumber *id = @((uint64_t)(uintptr_t)source);
        BOOL dropped = !sample || (flags & kVTEncodeInfo_FrameDropped);
        NSData *metadata = nil;
        NSData *data = nil;
        if (!status && !dropped)
            data = bk_annexb_sample(sample, e->hevc, bk_sample_is_keyframe(sample), &metadata, &status);
        [e->lock lock];
        NSValue *value = e->pixels[id];
        if (value) {
            CVPixelBufferRelease([value pointerValue]);
            [e->pixels removeObjectForKey:id];
        }
        e->inFlight--;
        if (!e->closed) {
            if (status)
                e->status = status;
            else
                [e->output addObject:@{
                    @"id" : id,
                    @"data" : data ?: [NSData data],
                    @"nals" : metadata ?: [NSData data],
                    @"dropped" : @(dropped)
                }];
        }
        [e->lock unlock];
    }
}

// H.264 444 has no public SDK profile constant. Use only a value actually
// declared by the hardware encoder, never invent a private profile string.
static NSString *hardware_h264444_profile(int width, int height) {
    NSDictionary *spec = @{(id)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder: @YES};
    CFDictionaryRef properties = NULL;
    OSStatus status = VTCopySupportedPropertyDictionaryForEncoder(width, height, kCMVideoCodecType_H264,
        (__bridge CFDictionaryRef)spec, NULL, &properties);
    if (status != noErr || !properties) { if (properties) CFRelease(properties); return nil; }
    NSDictionary *profile = [(__bridge NSDictionary *)properties objectForKey:(id)kVTCompressionPropertyKey_ProfileLevel];
    NSArray *values = [profile objectForKey:(id)kVTPropertySupportedValueListKey];
    NSString *selected = nil;
    for (id value in values) {
        if ([value isKindOfClass:[NSString class]] && [value hasPrefix:@"H264_"] &&
            [value rangeOfString:@"444"].location != NSNotFound && [value hasSuffix:@"_AutoLevel"]) {
            selected = [value retain];
            break;
        }
    }
    CFRelease(properties);
    return [selected autorelease];
}

int bk_encoder_supports_h264444(void) {
    @autoreleasepool { return hardware_h264444_profile(1920, 1080) != nil; }
}

// Query the hardware encoder's declared profiles without encoding a picture.
int bk_encoder_supports_hevc444(void) {
    @autoreleasepool {
        NSDictionary *spec = @{(id)kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder: @YES};
        CFDictionaryRef properties = NULL;
        OSStatus status = VTCopySupportedPropertyDictionaryForEncoder(1920, 1080, kCMVideoCodecType_HEVC,
            (__bridge CFDictionaryRef)spec, NULL, &properties);
        if (status != noErr || !properties) { if (properties) CFRelease(properties); return 0; }
        NSDictionary *profile = [(__bridge NSDictionary *)properties objectForKey:(id)kVTCompressionPropertyKey_ProfileLevel];
        NSArray *values = [profile objectForKey:(id)kVTPropertySupportedValueListKey];
        BOOL supported = [values containsObject:@"HEVC_Main444_AutoLevel"];
        CFRelease(properties);
        return supported;
    }
}

int bk_encoder_supports_hevc(void) {
    CFArrayRef encoders = NULL;
    if (VTCopyVideoEncoderList(NULL, &encoders) != noErr || !encoders)
        return 0;
    int supported = 0;
    for (CFIndex i = 0; i < CFArrayGetCount(encoders); i++) {
        CFDictionaryRef entry = CFArrayGetValueAtIndex(encoders, i);
        CFNumberRef value = CFDictionaryGetValue(entry, kVTVideoEncoderList_CodecType);
        CFBooleanRef hardware = CFDictionaryGetValue(entry, kVTVideoEncoderList_IsHardwareAccelerated);
        int32_t codec = 0;
        if (value && CFNumberGetValue(value, kCFNumberSInt32Type, &codec) && codec == kCMVideoCodecType_HEVC &&
            hardware == kCFBooleanTrue)
            supported = 1;
    }
    CFRelease(encoders);
    return supported;
}

bk_encoder *bk_encoder_open(const char *backend, const char *device, int w, int h, int fps_num,
                            int fps_den, int bitrate, int hevc, int disable_low_latency,
                            int h264_profile, bk_vt_creation_info *creation, char *error, size_t error_size) {
    @autoreleasepool {
        bk_vt_creation_info localCreation;
        if (!creation)
            creation = &localCreation;
        *creation = (bk_vt_creation_info){0};
        (void)backend;
        (void)device;
        bk_encoder *e = calloc(1, sizeof(*e));
        if (!e)
            return NULL;
        e->w = w;
        e->h = h;
        e->fps_num = fps_num;
        e->fps_den = fps_den;
        e->hevc = hevc;
        e->fullRange = hevc == 2 || (!hevc && h264_profile == 4);
        e->pixelFormat = e->fullRange ? kCVPixelFormatType_32BGRA
                                  : kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
        // HEVC lookahead can add two frame periods even with reordering disabled.
        // Admit one picture and use a worker so hardware encoding cannot block
        // asynchronous Submit. Retained frames still require a flush fallback.
        e->limit = hevc ? 1 : 2;
        if (hevc)
            e->worker = dispatch_queue_create("anykvm.hevc", dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0));
        e->lock = [NSLock new];
        e->output = [NSMutableArray new];
        e->pixels = [NSMutableDictionary new];
        // Default to Constrained Baseline; allow alternate H.264 profiles for decoder compatibility.
        // Keep frame reordering disabled independently of the selected profile.
        CFStringRef h264Profile = kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel;
        switch (h264_profile) {
        case 1:
            h264Profile = kVTProfileLevel_H264_Baseline_AutoLevel;
            break;
        case 2:
            h264Profile = kVTProfileLevel_H264_Main_AutoLevel;
            break;
        case 3:
            h264Profile = kVTProfileLevel_H264_High_AutoLevel;
            break;
        }
        if (!hevc && h264_profile == 4) {
            h264Profile = (CFStringRef)hardware_h264444_profile(w, h);
            if (!h264Profile) {
                snprintf(error, error_size, "VideoToolbox hardware does not declare an H.264 444 profile");
                bk_encoder_close(e);
                return NULL;
            }
        }
        OSStatus status = bk_vt_create_hardware_session(
            w, h, hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264,
            e->pixelFormat, !disable_low_latency, encoded, e,
            &e->session, creation);
        if (!status) {
            NSMutableDictionary *properties = [@{
                (id)kVTCompressionPropertyKey_RealTime : @YES,
                (id)kVTCompressionPropertyKey_AllowFrameReordering : @NO,
                (id)kVTCompressionPropertyKey_ProfileLevel :
                        hevc == 2 ? @"HEVC_Main444_AutoLevel" : hevc ? (id)kVTProfileLevel_HEVC_Main_AutoLevel : (id)h264Profile,
                (id)kVTCompressionPropertyKey_ExpectedFrameRate : @((double)fps_num / fps_den),
                (id)kVTCompressionPropertyKey_MaxKeyFrameInterval :
                    @(((int64_t)fps_num + fps_den - 1) / fps_den)
            } mutableCopy];
            if (hevc == 2) {
                properties[(id)kVTCompressionPropertyKey_AllowOpenGOP] = @NO;
            }
            if (e->fullRange) {
                properties[(id)kVTCompressionPropertyKey_ColorPrimaries] = (id)kCVImageBufferColorPrimaries_ITU_R_709_2;
                properties[(id)kVTCompressionPropertyKey_TransferFunction] = (id)kCVImageBufferTransferFunction_sRGB;
                properties[(id)kVTCompressionPropertyKey_YCbCrMatrix] = (id)kCVImageBufferYCbCrMatrix_ITU_R_709_2;
            }
            if (bitrate > 0)
                properties[(id)kVTCompressionPropertyKey_AverageBitRate] = @(bitrate * 1000);
            status = VTSessionSetProperties(e->session, (CFDictionaryRef)properties);
        }
        if (!status && creation->low_latency) {
            // Match the direct screen encoder: a single temporal layer and no VT LTR
            // acknowledgement protocol, while retaining low-latency rate control.
            status = VTSessionSetProperty(e->session,
                                          kVTCompressionPropertyKey_BaseLayerFrameRateFraction,
                                          (CFNumberRef) @1.0);
            if (!status) {
                if (@available(macOS 12.0, *))
                    status = VTSessionSetProperty(e->session, kVTCompressionPropertyKey_EnableLTR,
                                                  kCFBooleanFalse);
            }
        }
        if (!status && !hevc)
            status = bk_h264_reference_buffers(e->session);
        if (!status && hevc) {
            // M=0 requires frame N to be emitted before EncodeFrame(N) returns.
            // Optional: older hardware can reject this property. Keep the
            // pending-frame flush below for unsupported or nonconforming drivers.
            OSStatus delayStatus = VTSessionSetProperty(e->session,
                kVTCompressionPropertyKey_MaxFrameDelayCount, (CFNumberRef)@0);
            size_t used = strlen(creation->diagnostics);
            snprintf(creation->diagnostics + used, sizeof(creation->diagnostics) - used,
                "; HEVC MaxFrameDelayCount=0 status=%d (flush only if output pending)",
                (int)delayStatus);
        }
        if (!status)
            status = VTCompressionSessionPrepareToEncodeFrames(e->session);
        if (status) {
            snprintf(error, error_size, "VideoToolbox initialization failed (%d)", (int)status);
            bk_encoder_close(e);
            return NULL;
        }
        return e;
    }
}

static int can_submit(bk_encoder *e, char *error, size_t error_size) {
    [e->lock lock];
    int result =
        e->closed || e->status ? -1 : (!e->busy && e->inFlight + [e->output count] < e->limit);
    if (result < 0)
        snprintf(error, error_size, "VideoToolbox session failed (%d)", e->status);
    [e->lock unlock];
    return result;
}
int bk_encoder_ready(bk_encoder *e, char *error, size_t error_size) {
    return can_submit(e, error, error_size);
}

// Called on the HEVC worker after EncodeFrame. Do not flush a frame whose
// callback already completed. Never wait for a callback before the fallback:
// hardware lookahead might otherwise wait forever for another input picture.
static OSStatus complete_pending(bk_encoder *e) {
    [e->lock lock];
    OSStatus status = e->status;
    BOOL pending = e->inFlight != 0;
    if (!status) {
        if (pending) e->forcedFlushes++;
        else e->completedWithoutFlush++;
    }
    [e->lock unlock];
    if (status || !pending)
        return status;
    return VTCompressionSessionCompleteFrames(e->session, kCMTimeInvalid);
}

void bk_encoder_completion_stats(bk_encoder *e, uint64_t *completed, uint64_t *forced) {
    [e->lock lock];
    *completed = e->completedWithoutFlush;
    *forced = e->forcedFlushes;
    [e->lock unlock];
}

int bk_encoder_submit_pixel(bk_encoder *e, void *buffer, uint64_t frame_id, int idr, char *error,
                            size_t error_size) {
    @autoreleasepool {
        int ready = can_submit(e, error, error_size);
        if (ready <= 0)
            return ready;
        CVPixelBufferRef pixel = buffer, converted = NULL;
        if (!pixel || !frame_id) {
            snprintf(error, error_size, "invalid pixel buffer or submission ID");
            return -1;
        }
        OSStatus status = 0;
        OSType expected = e->pixelFormat;
        if (e->fullRange && (CVPixelBufferGetWidth(pixel) != (size_t)e->w || CVPixelBufferGetHeight(pixel) != (size_t)e->h || CVPixelBufferGetPixelFormatType(pixel) != expected)) {
            snprintf(error,error_size,"444 requires matching BGRA pixels");
            return -1;
        }
        if (CVPixelBufferGetWidth(pixel) != (size_t)e->w ||
            CVPixelBufferGetHeight(pixel) != (size_t)e->h ||
            CVPixelBufferGetPixelFormatType(pixel) != expected) {
            if (!e->transfer) {
                status = VTPixelTransferSessionCreate(NULL, &e->transfer);
                if (!status)
                    status =
                        VTSessionSetProperty(e->transfer, kVTPixelTransferPropertyKey_ScalingMode,
                                             kVTScalingMode_Letterbox);
            }
            if (!status)
                status = CVPixelBufferPoolCreatePixelBuffer(
                    NULL, VTCompressionSessionGetPixelBufferPool(e->session), &converted);
            if (!status)
                status = bk_transfer_nv12(e->transfer, pixel, converted);
            pixel = converted;
        }
        if (status) {
            if (converted)
                CVPixelBufferRelease(converted);
            snprintf(error, error_size, "VideoToolbox pixel transfer failed (%d)", (int)status);
            return -1;
        }
        NSNumber *key = @(frame_id);
        [e->lock lock];
        if (e->pixels[key]) {
            [e->lock unlock];
            if (converted)
                CVPixelBufferRelease(converted);
            snprintf(error, error_size, "duplicate submission ID");
            return -1;
        }
        e->pixels[key] = [NSValue valueWithPointer:CVPixelBufferRetain(pixel)];
        e->inFlight++;
        if (e->hevc)
            e->busy = YES;
        [e->lock unlock];
        NSDictionary *props = idr ? @{(id)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES} : nil;
        CMTime pts = CMTimeMake(e->frame++ * e->fps_den, e->fps_num);
        if (e->hevc) {
            dispatch_async(e->worker, ^{
              @autoreleasepool {
                  OSStatus result = VTCompressionSessionEncodeFrame(
                      e->session, pixel, pts, CMTimeMake(e->fps_den, e->fps_num),
                      (CFDictionaryRef)props, (void *)(uintptr_t)frame_id, NULL);
                  if (!result)
                      result = complete_pending(e);
                  [e->lock lock];
                  if (result) {
                      e->status = result;
                      NSValue *value = e->pixels[key];
                      if (value) {
                          CVPixelBufferRelease([value pointerValue]);
                          [e->pixels removeObjectForKey:key];
                          e->inFlight--;
                      }
                  }
                  e->busy = NO;
                  [e->lock unlock];
              }
            });
        } else {
            status = VTCompressionSessionEncodeFrame(
                e->session, pixel, pts, CMTimeMake(e->fps_den, e->fps_num), (CFDictionaryRef)props,
                (void *)(uintptr_t)frame_id, NULL);
        }
        if (converted)
            CVPixelBufferRelease(converted);
        if (status) {
            [e->lock lock];
            NSValue *value = e->pixels[key];
            if (value) {
                CVPixelBufferRelease([value pointerValue]);
                [e->pixels removeObjectForKey:key];
                e->inFlight--;
            }
            [e->lock unlock];
            snprintf(error, error_size, "VideoToolbox submit failed (%d)", (int)status);
            return -1;
        }
        return 1;
    }
}

int bk_encoder_submit(bk_encoder *e, const uint8_t *data, int w, int h, int format,
                      uint64_t frame_id, int idr, char *error, size_t error_size) {
    @autoreleasepool {
        int ready = can_submit(e, error, error_size);
        if (ready <= 0)
            return ready;
        if (e->fullRange && (format != 1 || w != e->w || h != e->h)) {
            snprintf(error,error_size,"444 requires matching BGRA input"); return -1;
        }
        OSType type = format == 1 ? kCVPixelFormatType_32BGRA
                      : format == 2 ? kCVPixelFormatType_422YpCbCr8
                      : format == 3 ? kCVPixelFormatType_422YpCbCr8_yuvs
                                    : e->pixelFormat;
        CVPixelBufferRef pixel = NULL;
        NSDictionary *attrs = @{(id)kCVPixelBufferIOSurfacePropertiesKey : @{}};
        CVReturn status = CVPixelBufferCreate(NULL, w, h, type, (CFDictionaryRef)attrs, &pixel);
        if (!status)
            status = CVPixelBufferLockBaseAddress(pixel, 0);
        if (!status) {
            if (format == 4) {
                for (int plane = 0; plane < 2; plane++) {
                    uint8_t *dest = CVPixelBufferGetBaseAddressOfPlane(pixel, plane);
                    size_t pitch = CVPixelBufferGetBytesPerRowOfPlane(pixel, plane);
                    const uint8_t *src = data + (plane ? w * h : 0);
                    for (int y = 0; y < (plane ? h / 2 : h); y++)
                        memcpy(dest + y * pitch, src + y * w, w);
                }
            } else {
                uint8_t *dest = CVPixelBufferGetBaseAddress(pixel);
                size_t pitch = CVPixelBufferGetBytesPerRow(pixel), row = w * (format == 1 ? 4 : 2);
                for (int y = 0; y < h; y++)
                    memcpy(dest + y * pitch, data + y * row, row);
            }
            if (e->fullRange) {
                // Preserve full-range 444 color metadata.
                CVBufferSetAttachment(pixel, kCVImageBufferColorPrimariesKey, kCVImageBufferColorPrimaries_ITU_R_709_2, kCVAttachmentMode_ShouldPropagate);
                CVBufferSetAttachment(pixel, kCVImageBufferTransferFunctionKey, kCVImageBufferTransferFunction_sRGB, kCVAttachmentMode_ShouldPropagate);
                CVBufferSetAttachment(pixel, kCVImageBufferYCbCrMatrixKey, kCVImageBufferYCbCrMatrix_ITU_R_709_2, kCVAttachmentMode_ShouldPropagate);
            }
            CVPixelBufferUnlockBaseAddress(pixel, 0);
        }
        int result;
        if (status) {
            snprintf(error, error_size, "VideoToolbox input allocation failed (%d)", status);
            result = -1;
        } else
            result = bk_encoder_submit_pixel(e, pixel, frame_id, idr, error, error_size);
        if (pixel)
            CVPixelBufferRelease(pixel);
        return result;
    }
}

int bk_encoder_receive_info(bk_encoder *e, void **lease, const uint8_t **data, size_t *size,
                       const bk_h26x_nal **nals, size_t *nal_count,
                       uint64_t *id, int *dropped, char *error, size_t error_size) {
    @autoreleasepool {
        *lease = NULL;
        *data = NULL;
        *size = 0;
        if (nals) *nals = NULL;
        if (nal_count) *nal_count = 0;
        [e->lock lock];
        if (e->status || e->closed) {
            snprintf(error, error_size, "VideoToolbox callback failed (%d)", e->status);
            [e->lock unlock];
            return -1;
        }
        if (e->busy || ![e->output count]) {
            [e->lock unlock];
            return 0;
        }
        NSDictionary *packet = e->output[0];
        NSData *bytes = packet[@"data"];
        *lease = [packet retain]; // Own both payload and its boundary-table view.
        *data = [bytes bytes];
        *size = [bytes length];
        *id = [packet[@"id"] unsignedLongLongValue];
        *dropped = [packet[@"dropped"] boolValue];
        NSData *metadata = packet[@"nals"];
        if (nals) *nals = metadata.bytes;
        if (nal_count) *nal_count = metadata.length / sizeof(bk_h26x_nal);
        [e->output removeObjectAtIndex:0];
        [e->lock unlock];
        return 1;
    }
}
int bk_encoder_receive(bk_encoder *e, void **lease, const uint8_t **data, size_t *size,
                       uint64_t *id, int *dropped, char *error, size_t error_size) {
    return bk_encoder_receive_info(e, lease, data, size, NULL, NULL, id, dropped, error, error_size);
}
void bk_encoder_packet_release(void *lease) {
    [(id)lease release];
}
int bk_encoder_flush(bk_encoder *e, char *error, size_t error_size) {
    // Compatibility calls wait for the existing worker, never flush concurrently.
    OSStatus status = 0;
    if (e->worker) {
        dispatch_sync(e->worker, ^{
                      });
        [e->lock lock];
        status = e->status;
        [e->lock unlock];
    } else
        status = VTCompressionSessionCompleteFrames(e->session, kCMTimeInvalid);
    if (status)
        snprintf(error, error_size, "VideoToolbox flush failed (%d)", (int)status);
    return status ? -1 : 0;
}
void bk_encoder_close(bk_encoder *e) {
    if (!e)
        return;
    [e->lock lock];
    e->closed = YES;
    [e->lock unlock];
    if (e->worker) {
        dispatch_sync(e->worker, ^{
                      });
        dispatch_release(e->worker);
    }
    // Drain any remaining work on teardown, after the HEVC worker has stopped.
    if (e->session) {
        VTCompressionSessionCompleteFrames(e->session, kCMTimeInvalid);
        VTCompressionSessionInvalidate(e->session);
        CFRelease(e->session);
    }
    if (e->transfer) {
        VTPixelTransferSessionInvalidate(e->transfer);
        CFRelease(e->transfer);
    }
    for (NSValue *value in [e->pixels allValues])
        CVPixelBufferRelease([value pointerValue]);
    [e->pixels release];
    [e->output release];
    [e->lock release];
    free(e);
}

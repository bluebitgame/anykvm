#ifndef ANYKVM_ANNEXB_DARWIN_H
#define ANYKVM_ANNEXB_DARWIN_H
#import <Foundation/Foundation.h>
#import <CoreMedia/CoreMedia.h>
#include <stdlib.h>
#include <string.h>
#include "../h26x/nal.h"

typedef struct {
    const uint8_t *bytes;
    size_t size;
} bk_parameter_set;

static OSStatus bk_block_read(CMBlockBufferRef block, const uint8_t *raw, size_t offset, void *dst,
                              size_t size) {
    if (raw) {
        memcpy(dst, raw + offset, size);
        return noErr;
    }
    return CMBlockBufferCopyDataBytes(block, offset, size, dst);
}

// Measure first, then allocate exactly once. Segmented CMBlockBuffers are read
// directly into final Annex-B storage instead of flattening the entire AVCC AU.
static NSData *bk_annexb_block_info(CMBlockBufferRef block, int nal_length,
                               const bk_parameter_set *parameters, size_t parameter_count,
                               NSData **metadata, OSStatus *status) {
    *status = noErr;
    if (metadata) *metadata = nil;
    size_t total = block ? CMBlockBufferGetDataLength(block) : 0;
    const size_t limit = 32 * 1024 * 1024;
    if (!total || total > limit || nal_length < 1 || nal_length > 4) {
        *status = -3;
        return nil;
    }
    size_t contiguous = 0;
    char *pointer = NULL;
    OSStatus result = CMBlockBufferGetDataPointer(block, 0, &contiguous, NULL, &pointer);
    const uint8_t *raw = !result && contiguous == total ? (const uint8_t *)pointer : NULL;
    size_t output_size = 0;
    for (size_t i = 0; i < parameter_count; i++) {
        if (!parameters[i].bytes || !parameters[i].size || output_size > limit - 4 ||
            parameters[i].size > limit - output_size - 4) {
            *status = -3;
            return nil;
        }
        output_size += 4 + parameters[i].size;
    }
    size_t offset = 0;
    size_t nal_count = parameter_count;
    while (offset < total) {
        if (total - offset < (size_t)nal_length) {
            *status = -3;
            return nil;
        }
        uint8_t length[4];
        *status = bk_block_read(block, raw, offset, length, nal_length);
        if (*status)
            return nil;
        uint32_t n = 0;
        for (int i = 0; i < nal_length; i++)
            n = (n << 8) | length[i];
        offset += nal_length;
        if (!n || n > total - offset || output_size > limit - 4 || n > limit - output_size - 4) {
            *status = -3;
            return nil;
        }
        output_size += 4 + n;
        nal_count++;
        offset += n;
    }
    // Store the small boundary table beside the payload in the same allocation.
    // The NSData lease owns both; the metadata view never owns that storage.
    size_t table_offset = (output_size + 3) & ~(size_t)3;
    BOOL indexed = metadata && nal_count <= 512;
    uint8_t *output = malloc(indexed ? table_offset + nal_count * sizeof(bk_h26x_nal) : output_size);
    if (!output) {
        *status = -4;
        return nil;
    }
    const uint8_t start[] = {0, 0, 0, 1};
    bk_h26x_nal *table = indexed ? (bk_h26x_nal *)(output + table_offset) : NULL;
    size_t index = 0;
    size_t written = 0;
    for (size_t i = 0; i < parameter_count; i++) {
        if (table) table[index++] = (bk_h26x_nal){(uint32_t)written, (uint32_t)(4 + parameters[i].size)};
        memcpy(output + written, start, 4);
        written += 4;
        memcpy(output + written, parameters[i].bytes, parameters[i].size);
        written += parameters[i].size;
    }
    offset = 0;
    while (offset < total) {
        uint8_t length[4];
        *status = bk_block_read(block, raw, offset, length, nal_length);
        if (*status) {
            free(output);
            return nil;
        }
        uint32_t n = 0;
        for (int i = 0; i < nal_length; i++)
            n = (n << 8) | length[i];
        offset += nal_length;
        if (table) table[index++] = (bk_h26x_nal){(uint32_t)written, 4 + n};
        memcpy(output + written, start, 4);
        written += 4;
        *status = bk_block_read(block, raw, offset, output + written, n);
        if (*status) {
            free(output);
            return nil;
        }
        written += n;
        offset += n;
    }
    NSData *data = [NSData dataWithBytesNoCopy:output length:output_size freeWhenDone:YES];
    if (table) *metadata = [NSData dataWithBytesNoCopy:table length:nal_count * sizeof(*table) freeWhenDone:NO];
    return data;
}

static NSData *bk_annexb_block(CMBlockBufferRef block, int nal_length,
    const bk_parameter_set *parameters, size_t parameter_count, OSStatus *status) {
    return bk_annexb_block_info(block, nal_length, parameters, parameter_count, NULL, status);
}

static BOOL bk_sample_is_keyframe(CMSampleBufferRef sample) {
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sample, false);
    return !attachments || !CFArrayGetCount(attachments) ||
           !CFDictionaryContainsKey(CFArrayGetValueAtIndex(attachments, 0),
                                    kCMSampleAttachmentKey_NotSync);
}

static NSData *bk_annexb_sample(CMSampleBufferRef sample, BOOL hevc, BOOL key,
                                NSData **metadata, OSStatus *status) {
    CMFormatDescriptionRef format = CMSampleBufferGetFormatDescription(sample);
    int length_bytes = 0;
    size_t count = 0;
    if (hevc)
        *status = CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(format, 0, NULL, NULL, &count, &length_bytes);
    else
        *status = CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, 0, NULL, NULL, &count, &length_bytes);
    if (*status)
        return nil;

    bk_parameter_set parameters[64];
    size_t prefix_count = key ? count : 0;
    if (prefix_count > sizeof(parameters) / sizeof(parameters[0])) {
        *status = -2;
        return nil;
    }
    for (size_t i = 0; i < prefix_count; i++) {
        if (hevc)
            *status = CMVideoFormatDescriptionGetHEVCParameterSetAtIndex(format, i, &parameters[i].bytes,
                                                                         &parameters[i].size, NULL, NULL);
        else
            *status = CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, i, &parameters[i].bytes,
                                                                         &parameters[i].size, NULL, NULL);
        if (*status)
            return nil;
    }
    return bk_annexb_block_info(CMSampleBufferGetDataBuffer(sample), length_bytes,
                                parameters, prefix_count, metadata, status);
}
#endif

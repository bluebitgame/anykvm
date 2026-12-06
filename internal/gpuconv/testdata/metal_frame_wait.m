#import "../progressive_darwin.m"
#include <assert.h>

int main(int argc, const char **argv) {
    @autoreleasepool {
        assert(argc == 3);
        char error[8192] = {0};
        NSData *shader = [NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
        NSData *surface = [NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
        bk_metal_progressive *p = bk_metal_progressive_new(shader.bytes, shader.length, error, sizeof(error));
        if (!p) { fprintf(stderr, "%s\n", error); return 1; }
        assert(!bk_metal_progressive_surface_init(p, surface.bytes, surface.length, error, sizeof(error)));

        CVPixelBufferRef pixel = NULL;
        NSDictionary *attrs = @{(id)kCVPixelBufferIOSurfacePropertiesKey: @{}};
        assert(!CVPixelBufferCreate(NULL, 128, 64, kCVPixelFormatType_32BGRA, (CFDictionaryRef)attrs, &pixel));
        CVPixelBufferLockBaseAddress(pixel, 0);
        uint8_t *data = CVPixelBufferGetBaseAddress(pixel);
        size_t stride = CVPixelBufferGetBytesPerRow(pixel);
        for (unsigned y = 0; y < 64; y++) for (unsigned x = 0; x < 128; x++) {
            uint32_t color = 0xff000000u | ((x * 17 + y * 3) & 255) |
                (((x * 7 + y * 11) & 255) << 8) | (((x * 5 + y * 13) & 255) << 16);
            memcpy(data + y * stride + x * 4, &color, 4);
        }
        CVPixelBufferUnlockBaseAddress(pixel, 0);
        uint32_t params[12] = {128, 64, 0, 0, 128, 64, 0, 0, 128, 64, 1, 0};

        for (int private = 0; private < 2; private++) {
            if (private) {
                bk_metal_progressive_free(p);
                p = bk_metal_progressive_new(shader.bytes, shader.length, error, sizeof(error));
                assert(p);
                assert(!bk_metal_progressive_surface_init(p, surface.bytes, surface.length, error, sizeof(error)));
            }
            p->private_status = private;
            p->private_output = private;
            id<MTLSharedEvent> gate = [p->device newSharedEvent];
            id<MTLCommandBuffer> blocked = [p->queue commandBuffer];
            [blocked encodeWaitForEvent:gate value:1];
            [blocked commit];
            void *frame = NULL;
            assert(!bk_metal_frame_view_submit(p, (uintptr_t)pixel, params, 12, 6, 8, 50, &frame, error, sizeof(error)));
            assert(((bk_metal_frame_view *)frame)->jobs[0]->buffers[5].storageMode ==
                (private ? MTLStorageModePrivate : MTLStorageModeShared));
            const bk_progressive_frame_output *output = NULL;
            assert(bk_metal_frame_view_poll(frame, &output, error, sizeof(error)) == 1);
            dispatch_semaphore_t entered = dispatch_semaphore_create(0);
            dispatch_semaphore_t finished = dispatch_semaphore_create(0);
            dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                @autoreleasepool {
                    const bk_progressive_frame_output *ready = NULL;
                    char message[1024] = {0};
                    dispatch_semaphore_signal(entered);
                    assert(!bk_metal_frame_view_wait(frame, &ready, message, sizeof(message)));
                    assert(ready && ready->tiles == 2 && ready->plan);
                    dispatch_semaphore_signal(finished);
                }
            });
            dispatch_semaphore_wait(entered, DISPATCH_TIME_FOREVER);
            assert(dispatch_semaphore_wait(finished, dispatch_time(DISPATCH_TIME_NOW, 20 * NSEC_PER_MSEC)));
            // Submission must remain available while the completion owner sleeps.
            void *next = NULL;
            assert(!bk_metal_frame_view_submit(p, (uintptr_t)pixel, params, 12, 6, 0, 100, &next, error, sizeof(error)));
            gate.signaledValue = 1;
            assert(!dispatch_semaphore_wait(finished, dispatch_time(DISPATCH_TIME_NOW, 10 * NSEC_PER_SEC)));
            // A blocking wait consumes each semaphore once; subsequent polls/waits
            // must reuse the published view instead of waiting for a second signal.
            assert(!bk_metal_frame_view_poll(frame, &output, error, sizeof(error)));
            assert(!bk_metal_frame_view_wait(frame, &output, error, sizeof(error)));
            bk_metal_frame_view_free(p, frame);
            assert(!bk_metal_frame_view_wait(next, &output, error, sizeof(error)));
            bk_metal_frame_view_free(p, next);
            dispatch_release(entered);
            dispatch_release(finished);
            [gate release];
        }

        // Failure publication must wake the same blocking consumer and preserve
        // the original error. No Metal buffers need to be read on this path.
        bk_metal_job failed = {0};
        failed.done = dispatch_semaphore_create(0);
        failed.failed = 1;
        snprintf(failed.error, sizeof(failed.error), "injected completion failure");
        bk_metal_frame_view failed_frame = {0};
        failed_frame.jobs[0] = &failed;
        dispatch_semaphore_signal(failed.done);
        const bk_progressive_frame_output *output = NULL;
        assert(bk_metal_frame_view_wait(&failed_frame, &output, error, sizeof(error)) == -1);
        assert(!strcmp(error, "injected completion failure"));
        assert(bk_metal_frame_view_wait(&failed_frame, &output, error, sizeof(error)) == -1);
        dispatch_release(failed.done);
        CVPixelBufferRelease(pixel);
        bk_metal_progressive_free(p);
        puts("Metal callback wait: gated completion, overlapping submission, repeated reads, private readback and failure passed");
    }
    return 0;
}

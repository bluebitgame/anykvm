// Synthetic stop completions: no desktop capture or permissions required.
#import "../screen_darwin.m"
#include <assert.h>

@interface FakeStopStream : NSObject {
@public
    int calls, failures;
    BOOL neverCompletes;
    void (^lateCompletion)(NSError *);
}
@end
@implementation FakeStopStream
- (void)stopCaptureWithCompletionHandler:(void (^)(NSError *))completion {
    calls++;
    if (neverCompletes) {
        [lateCompletion release];
        lateCompletion = [completion copy];
        return;
    }
    completion(calls <= failures ? [NSError errorWithDomain:@"SyntheticStop" code:42 userInfo:nil] : nil);
}
- (void)removeStreamOutput:(id)output type:(SCStreamOutputType)type error:(NSError **)error {}
- (void)dealloc { [lateCompletion release]; [super dealloc]; }
@end

int main(void) {
    @autoreleasepool {
        FakeStopStream *stream = [FakeStopStream new];
        assert(!bk_screen_stop_stream((SCStream *)stream, 0.001));
        assert(stream->calls == 1);
        stream->calls = 0; stream->failures = 1;
        assert(!bk_screen_stop_stream((SCStream *)stream, 0.001));
        assert(stream->calls == 2);
        stream->calls = 0; stream->failures = 2;
        assert([bk_screen_stop_stream((SCStream *)stream, 0.001) containsString:@"SyntheticStop:42"]);
        assert(stream->calls == 2);
        stream->calls = 0; stream->neverCompletes = YES;
        assert([bk_screen_stop_stream((SCStream *)stream, 0.001) containsString:@"timed out"]);
        assert(stream->calls == 2);
        stream->lateCompletion(nil); // Completion after timeout must remain safe.
        [stream release];

        BKScreen *screen = [BKScreen new];
        stream = [FakeStopStream new]; stream->failures = 2;
        screen->stream = (SCStream *)stream;
        char error[1024];
        [screen retain];
        assert(!bk_screen_close_checked(screen, error, sizeof(error)));
        assert(screen->closed && screen->stream == nil && screen->encoder == NULL);
        assert(screen->lastPixel == NULL && screen->pendingSample == NULL);
        [screen release];
        assert(strstr(error, "SyntheticStop"));
        screen = [BKScreen new];
        stream = [FakeStopStream new]; screen->stream = (SCStream *)stream;
        assert(bk_screen_close_checked(screen, error, sizeof(error)));
        assert(error[0] == 0);
        assert(bk_screen_close_checked(NULL, error, sizeof(error)));
    }
    return 0;
}

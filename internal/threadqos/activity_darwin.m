//go:build darwin && cgo

#import <Foundation/Foundation.h>

void *anykvm_audio_activity_begin(void) {
    @autoreleasepool {
        id token = [[NSProcessInfo processInfo]
            beginActivityWithOptions:NSActivityUserInitiatedAllowingIdleSystemSleep | NSActivityLatencyCritical
            reason:@"AnyKVM realtime audio streaming"];
        return (__bridge_retained void *)token;
    }
}
void anykvm_audio_activity_end(void *opaque) {
    @autoreleasepool {
        id token = (__bridge_transfer id)opaque;
        [[NSProcessInfo processInfo] endActivity:token];
    }
}

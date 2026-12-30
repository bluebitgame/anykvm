#include "../screen_darwin.m"
#include <assert.h>
#include <string.h>

// Exercise native resume handling without opening a display or broadcasting
// a fake unlock notification to other applications.
int main(void) {
 @autoreleasepool {
  // Native virtual pixels ignore both output overrides and physical-source
  // ceilings, preserving odd rows through chroma padding rather than scaling.
  for (int codec = 0; codec <= 3; codec++) {
   CGSize native = bk_screen_output_size(2560, 1369, 640, 480, codec, YES, YES, 1920, 1080);
   assert(native.width == 2560 && native.height == (codec ? 1370 : 1369));
   CGSize physical = bk_screen_output_size(2560, 1440, 3840, 2160, codec, YES, NO, 1920, 1080);
   assert(physical.width == 1920 && physical.height == 1080);
  }
  for (NSString *name in @[@"com.apple.screenIsUnlocked", NSWorkspaceDidWakeNotification, NSWorkspaceScreensDidWakeNotification, NSWorkspaceSessionDidBecomeActiveNotification]) {
   BKScreen *s = [[BKScreen alloc] init];
   s->lastStatus = SCFrameStatusIdle; s->completeFrames = 1;
   char detail[512];
   assert(bk_screen_idle_status(s, detail, sizeof(detail)) == 1);
   NSNotification *note = [NSNotification notificationWithName:name object:nil];
   if ([name isEqualToString:@"com.apple.screenIsUnlocked"]) [s desktopResumed:note];
   else [[[NSWorkspace sharedWorkspace] notificationCenter] postNotification:note];
   void *lease = NULL, *data = NULL, *pixel = NULL;
   int size, w, h, sw, sh; long long age;
   assert(bk_screen_take_geometry(s, &lease, &data, &pixel, &size, &w, &h, &sw, &sh, NULL, &age, detail, sizeof(detail)) == -1);
   assert(strstr(detail, "desktop resumed") != NULL);
   assert(bk_screen_idle_status(s, detail, sizeof(detail)) == 0);
   [s shutdown]; [s release];
  }
  BKScreen *closed = [[BKScreen alloc] init];
  [closed shutdown];
  [closed desktopResumed:[NSNotification notificationWithName:NSWorkspaceDidWakeNotification object:nil]];
  assert(closed->failure == nil);
  [closed release];

  // didStopWithError marks the stream stopped so shutdown does not call stopCapture again.
  BKScreen *stopped = [[BKScreen alloc] init];
  NSError *stopErr = [NSError errorWithDomain:@"SCStreamErrorDomain" code:-3808 userInfo:@{NSLocalizedDescriptionKey: @"display asleep"}];
  [stopped stream:nil didStopWithError:stopErr];
  assert(stopped->streamStopped == YES && stopped->failure != nil);
  assert([stopped shutdown] == nil);
  [stopped release];

  // Triggering BKScreenCancel wakes a blocked BKScreenResult immediately.
  void *cancel = bk_screen_cancel_new();
  BKScreenResult *pending = [[BKScreenResult alloc] init];
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 20 * NSEC_PER_MSEC),
      dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
          bk_screen_cancel_trigger(cancel);
      });
  long long begin = bk_screen_host_ns();
  assert([pending waitWithCancel:(BKScreenCancel *)cancel] == NO);
  assert((bk_screen_host_ns() - begin) < 2 * NSEC_PER_SEC);
  [pending release];
  bk_screen_cancel_free(cancel);
 }
 return 0;
}

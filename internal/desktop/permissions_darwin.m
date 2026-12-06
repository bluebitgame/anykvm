//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>

static int permission_state(void) {
    return (CGPreflightScreenCaptureAccess() ? 1 : 0) |
        (AXIsProcessTrusted() ? 2 : 0);
}

// Called only on the original main thread, after AppKit setup and before
// server/capture startup. No permission is granted or reset programmatically.
int anykvm_desktop_permissions(void) {
    @autoreleasepool {
        int state = permission_state();
        if (state == 3) return state;
        if (!(state & 1)) CGRequestScreenCaptureAccess();
        if (!(state & 2)) {
            NSDictionary *options = @{(__bridge NSString *)kAXTrustedCheckOptionPrompt: @YES};
            AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)options);
        }
        state = permission_state();
        if (state == 3) return state;

        NSMutableArray<NSString *> *missing = [NSMutableArray array];
        if (!(state & 1)) [missing addObject:@"Screen Recording is required to stream this Mac's displays."];
        if (!(state & 2)) [missing addObject:@"Accessibility is required for remote keyboard and mouse input."];
        [missing addObject:@"Allow AnyKVM in System Settings > Privacy & Security. macOS may show a separate permission request. After granting access, quit and reopen AnyKVM yourself. You can continue without these permissions to configure or use other sources."];

        NSAlert *alert = [NSAlert new];
        alert.alertStyle = NSAlertStyleWarning;
        alert.messageText = @"AnyKVM needs your permission";
        alert.informativeText = [missing componentsJoinedByString:@"\n\n"];
        if (!(state & 1)) [alert addButtonWithTitle:@"Open Screen Recording Settings"];
        if (!(state & 2)) [alert addButtonWithTitle:@"Open Accessibility Settings"];
        [alert addButtonWithTitle:@"Continue"];
        [NSApp activateIgnoringOtherApps:YES];
        NSModalResponse response = [alert runModal];
        NSInteger selected = response - NSAlertFirstButtonReturn;
        NSString *pane = nil;
        if (!(state & 1)) {
            if (selected == 0) pane = @"Privacy_ScreenCapture";
            selected--;
        }
        if (!(state & 2) && selected == 0 && !pane) pane = @"Privacy_Accessibility";
        if (pane) {
            NSString *url = [@"x-apple.systempreferences:com.apple.preference.security?" stringByAppendingString:pane];
            [[NSWorkspace sharedWorkspace] openURL:[NSURL URLWithString:url]];
        }
        return permission_state();
    }
}

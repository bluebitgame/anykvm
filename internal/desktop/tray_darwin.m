//go:build darwin && cgo

#import <Cocoa/Cocoa.h>

extern void anykvmDesktopAction(int action);

@interface AnyKVMMenu : NSObject <NSMenuDelegate, NSApplicationDelegate>
@property(nonatomic, strong) NSStatusItem *status;
@property(nonatomic, strong) NSMenuItem *login;
@property(nonatomic, copy) NSString *url;
@property(nonatomic, copy) NSString *logPath;
@end

@implementation AnyKVMMenu
- (void)open:(id)sender { [[NSWorkspace sharedWorkspace] openURL:[NSURL URLWithString:self.url]]; }
- (void)openLog:(id)sender { [[NSWorkspace sharedWorkspace] openURL:[NSURL fileURLWithPath:self.logPath]]; }
- (void)toggleLogin:(id)sender { anykvmDesktopAction(1); }
- (void)quit:(id)sender { anykvmDesktopAction(0); }
- (void)menuWillOpen:(NSMenu *)menu { anykvmDesktopAction(2); }
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)app {
    anykvmDesktopAction(0);
    return NSTerminateCancel; // The server finishes releasing resources first.
}
@end

static AnyKVMMenu *controller;

void anykvm_tray_login_state(int enabled) { controller.login.state = enabled ? NSControlStateValueOn : NSControlStateValueOff; }

void anykvm_tray_start(const char *url, const char *logPath) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        [NSApp disableRelaunchOnLogin];
        controller = [AnyKVMMenu new];
        controller.url = [NSString stringWithUTF8String:url];
        controller.logPath = [NSString stringWithUTF8String:logPath];
        NSApp.delegate = controller;
        controller.status = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
        NSImage *icon = [NSImage imageWithSystemSymbolName:@"display.2" accessibilityDescription:@"AnyKVM"];
        icon.template = YES;
        controller.status.button.image = icon;
        controller.status.button.toolTip = @"AnyKVM";
        NSMenu *menu = [[NSMenu alloc] initWithTitle:@"AnyKVM"];
        menu.autoenablesItems = NO;
        menu.delegate = controller;
        controller.login = [menu addItemWithTitle:@"Start at login" action:@selector(toggleLogin:) keyEquivalent:@""];
        [menu addItemWithTitle:@"Open log" action:@selector(openLog:) keyEquivalent:@""];
        [menu addItem:[NSMenuItem separatorItem]];
        NSMenuItem *open = [menu addItemWithTitle:@"Settings" action:@selector(open:) keyEquivalent:@","];
        open.enabled = controller.url.length > 0;
        [menu addItemWithTitle:@"Quit" action:@selector(quit:) keyEquivalent:@"q"];
        for (NSMenuItem *item in menu.itemArray) item.target = controller;
        controller.status.menu = menu;
        anykvmDesktopAction(2);
        [NSApp finishLaunching];
    }
}

void anykvm_tray_stop(void) {
    NSApp.delegate = nil;
    [[NSStatusBar systemStatusBar] removeStatusItem:controller.status];
    controller = nil;
}

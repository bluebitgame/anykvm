//go:build darwin && cgo

#import <ServiceManagement/ServiceManagement.h>
#include <string.h>

// Return the system state, including registrations awaiting user approval.
int anykvm_login_status(void) {
    if (@available(macOS 13, *)) {
        SMAppServiceStatus status = SMAppService.mainAppService.status;
        return status == SMAppServiceStatusEnabled || status == SMAppServiceStatusRequiresApproval;
    }
    return -1;
}

char *anykvm_login_set(int enabled) {
    @autoreleasepool {
        if (@available(macOS 13, *)) {
            if (anykvm_login_status() == enabled) return NULL;
            NSError *error = nil;
            BOOL ok = enabled ? [SMAppService.mainAppService registerAndReturnError:&error]
                              : [SMAppService.mainAppService unregisterAndReturnError:&error];
            return ok ? NULL : strdup(error.localizedDescription.UTF8String ?: "Login item update failed");
        }
        return strdup("Open at Login requires macOS 13 or later");
    }
}

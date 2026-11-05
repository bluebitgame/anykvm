#ifndef ANYKVM_SHADER_DIAGNOSTICS_H
#define ANYKVM_SHADER_DIAGNOSTICS_H

#include <limits.h>
#include <stdio.h>
#include <string.h>

// FXC places warnings before errors. Preserve the first error even when the
// caller's message buffer cannot hold the full diagnostic blob.
static void bk_shader_compile_error(char *error, size_t capacity, const char *kind,
    const char *entry, unsigned long status, const char *diagnostic, size_t bytes) {
    if (!diagnostic || !bytes) {
        diagnostic = "no compiler diagnostics";
        bytes = strlen(diagnostic);
    } else {
        for (size_t i = 0; i + 8 <= bytes; i++) {
            if (memcmp(diagnostic + i, ": error ", 8)) continue;
            while (i && diagnostic[i - 1] != '\n') i--;
            diagnostic += i;
            bytes -= i;
            break;
        }
    }
    snprintf(error, capacity, "%s %s compile (0x%08lx): %.*s", kind, entry, status,
        (int)(bytes > INT_MAX ? INT_MAX : bytes), diagnostic);
}

#endif

// Shader fixtures exchange byte-exact pixels, coefficients and JPEG payloads.
// Windows text mode treats 0x1a as EOF and translates line endings.
#ifndef ANYKVM_TEST_BINARY_STDIO_H
#define ANYKVM_TEST_BINARY_STDIO_H

#ifdef _WIN32
#include <cstdio>
#include <fcntl.h>
#include <io.h>
#endif

inline bool binaryStdio() {
#ifdef _WIN32
    if (_setmode(_fileno(stdin), _O_BINARY) == -1 ||
        _setmode(_fileno(stdout), _O_BINARY) == -1) {
        perror("binary shader fixture stdio");
        return false;
    }
#endif
    return true;
}

#endif

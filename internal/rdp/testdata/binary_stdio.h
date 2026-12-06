#ifndef ANYKVM_RDP_TEST_BINARY_STDIO_H
#define ANYKVM_RDP_TEST_BINARY_STDIO_H
#include <stdio.h>
#ifdef _WIN32
#include <fcntl.h>
#include <io.h>
#endif
static int binary_stdio(void) {
#ifdef _WIN32
    return _setmode(_fileno(stdin), _O_BINARY) != -1 &&
           _setmode(_fileno(stdout), _O_BINARY) != -1;
#else
    return 1;
#endif
}
#endif

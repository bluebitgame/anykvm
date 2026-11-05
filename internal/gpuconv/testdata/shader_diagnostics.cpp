#include <cassert>
#include <string>
#include <vector>
#include "../shader_diagnostics.h"

int main() {
    std::string messages;
    for (int i = 0; i < 100; i++) messages += "shader(126): warning X3078: loop variable scope\n";
    messages += "shader(615): error X3511: compile failed\nshader(616): error X3000: second failure\n";
    // ID3DBlob gives a byte count; do not require an extra terminating byte.
    std::vector<char> blob(messages.begin(), messages.end());
    char error[1024] = {};
    bk_shader_compile_error(error, sizeof(error), "Progressive", "encodeIndependent",
        0x80004005ul, blob.data(), blob.size());
    assert(strstr(error, "Progressive encodeIndependent compile (0x80004005): shader(615): error X3511"));
    assert(!strstr(error, "warning"));
    assert(strstr(error, "second failure"));

    const char warning[] = "warning only";
    bk_shader_compile_error(error, sizeof(error), "surface", "main", 0x80004005ul,
        warning, sizeof(warning) - 1);
    assert(strstr(error, "surface main compile (0x80004005): warning only"));
    bk_shader_compile_error(error, sizeof(error), "surface", "main", 0x80004005ul, nullptr, 0);
    assert(strstr(error, "no compiler diagnostics"));

    char tiny[3] = {'x', 'x', 'x'};
    bk_shader_compile_error(tiny, 1, "surface", "main", 0, blob.data(), blob.size());
    assert(tiny[0] == 0 && tiny[1] == 'x' && tiny[2] == 'x');
    bk_shader_compile_error(tiny, 0, "surface", "main", 0, blob.data(), blob.size());
    assert(tiny[1] == 'x' && tiny[2] == 'x');
}

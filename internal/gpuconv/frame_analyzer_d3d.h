#ifndef BK_FRAME_ANALYZER_D3D_H
#define BK_FRAME_ANALYZER_D3D_H
#include "d3d_buffer.h"
#define BK_FRAME_BUFFER bk_d3d_buffer
#include "frame_analyzer.h"
#undef BK_FRAME_BUFFER
static int bk_frame_buffer_reserve(void *owner,bk_d3d_buffer *b,size_t bytes,int kind,char *error,size_t capacity) {
    HRESULT hr=bk_d3d_buffer_reserve(owner,b,(UINT)bytes,
        D3D11_BIND_UNORDERED_ACCESS|(kind==BK_FRAME_PIXELS?D3D11_BIND_SHADER_RESOURCE:0),
        kind==BK_FRAME_PIXELS?D3D11_RESOURCE_MISC_BUFFER_ALLOW_RAW_VIEWS:D3D11_RESOURCE_MISC_BUFFER_STRUCTURED,0);
    if(FAILED(hr))snprintf(error,capacity,"frame analysis buffer: 0x%08lx",(unsigned long)hr);
    return FAILED(hr)?-1:0;
}
static void bk_frame_buffer_free(void *owner,bk_d3d_buffer *b) {(void)owner;bk_d3d_buffer_free(b);}
#endif

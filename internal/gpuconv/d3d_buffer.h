#ifndef BK_D3D_BUFFER_H
#define BK_D3D_BUFFER_H
#include <d3d11.h>

// JPEG and RemoteFX share storage management. Each encoder owns its instances;
// allocation size and resource bindings are policies, not separate allocators.
typedef struct {
    ID3D11Buffer *buffer;
    ID3D11ShaderResourceView *srv;
    ID3D11UnorderedAccessView *uav;
    UINT bytes;
} bk_d3d_buffer;

static void bk_d3d_buffer_free(bk_d3d_buffer *b) {
    if(b->srv)ID3D11ShaderResourceView_Release(b->srv);
    if(b->uav)ID3D11UnorderedAccessView_Release(b->uav);
    if(b->buffer)ID3D11Buffer_Release(b->buffer);
    *b=(bk_d3d_buffer){0};
}
static HRESULT bk_d3d_buffer_reserve(ID3D11Device *device,bk_d3d_buffer *b,UINT bytes,
    UINT bind,UINT misc,int exact) {
    if(b->buffer&&(exact?b->bytes==bytes:b->bytes>=bytes))return S_OK;
    int structured=(misc&D3D11_RESOURCE_MISC_BUFFER_STRUCTURED)!=0;
    bk_d3d_buffer next={0};
    D3D11_BUFFER_DESC desc={.ByteWidth=bytes,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=bind,
        .MiscFlags=misc,.StructureByteStride=structured?4u:0u};
    HRESULT hr=ID3D11Device_CreateBuffer(device,&desc,NULL,&next.buffer);
    if(FAILED(hr))goto failed;
    if(bind&D3D11_BIND_SHADER_RESOURCE) {
        D3D11_SHADER_RESOURCE_VIEW_DESC view={.Format=structured?DXGI_FORMAT_UNKNOWN:DXGI_FORMAT_R32_TYPELESS,
            .ViewDimension=structured?D3D11_SRV_DIMENSION_BUFFER:D3D11_SRV_DIMENSION_BUFFEREX};
        if(structured)view.Buffer.NumElements=bytes/4;
        else {view.BufferEx.NumElements=bytes/4;view.BufferEx.Flags=D3D11_BUFFEREX_SRV_FLAG_RAW;}
        hr=ID3D11Device_CreateShaderResourceView(device,(ID3D11Resource *)next.buffer,&view,&next.srv);
        if(FAILED(hr))goto failed;
    }
    if(bind&D3D11_BIND_UNORDERED_ACCESS) {
        D3D11_UNORDERED_ACCESS_VIEW_DESC view={.Format=structured?DXGI_FORMAT_UNKNOWN:DXGI_FORMAT_R32_TYPELESS,
            .ViewDimension=D3D11_UAV_DIMENSION_BUFFER};
        view.Buffer.NumElements=bytes/4;view.Buffer.Flags=structured?0:D3D11_BUFFER_UAV_FLAG_RAW;
        hr=ID3D11Device_CreateUnorderedAccessView(device,(ID3D11Resource *)next.buffer,&view,&next.uav);
        if(FAILED(hr))goto failed;
    }
    next.bytes=bytes;bk_d3d_buffer_free(b);*b=next;return S_OK;
failed:
    bk_d3d_buffer_free(&next);return hr;
}
#endif

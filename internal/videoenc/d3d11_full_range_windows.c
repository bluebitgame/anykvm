//go:build windows && cgo

#define BK_VENDOR_IMPLEMENTATION
#include "vendor_windows.h"
#include "full_range_nv12_dxbc.h"

#define DROP(type, p) do { if (p) { type##_Release(p); p = NULL; } } while (0)
#define TRY(call) do { hr = (call); if (FAILED(hr)) return hr; } while (0)

void bk_d3d_full_close(bk_d3d_converter *e) {
    DROP(ID3D11VertexShader, e->full_vertex);
    DROP(ID3D11PixelShader, e->full_luma); DROP(ID3D11PixelShader, e->full_chroma);
    DROP(ID3D11ShaderResourceView, e->full_source);
    DROP(ID3D11RenderTargetView, e->full_y); DROP(ID3D11RenderTargetView, e->full_uv);
    DROP(ID3D11Buffer, e->full_geometry); DROP(ID3D11SamplerState, e->full_sampler);
    DROP(ID3D11RasterizerState, e->full_raster);
    e->full_destination = NULL;
}

// This context is private to the serialized encoder worker. Plane views work
// at FL10_1, as exercised by QsvMft's GPU NV12 probe on the same Intel driver.
HRESULT bk_d3d_full_range(bk_d3d_converter *e, ID3D11Device *device, ID3D11DeviceContext *context,
                          ID3D11Texture2D *destination, const bk_vendor_options *o, int rotation) {
    HRESULT hr;
    if (rotation != 0 && rotation != 90 && rotation != 180 && rotation != 270) return E_INVALIDARG;
    if (!e->full_vertex) TRY(ID3D11Device_CreateVertexShader(device, bk_video_nv12_dxbc_0, sizeof(bk_video_nv12_dxbc_0), NULL, &e->full_vertex));
    if (!e->full_luma) TRY(ID3D11Device_CreatePixelShader(device, bk_video_nv12_dxbc_1, sizeof(bk_video_nv12_dxbc_1), NULL, &e->full_luma));
    if (!e->full_chroma) TRY(ID3D11Device_CreatePixelShader(device, bk_video_nv12_dxbc_2, sizeof(bk_video_nv12_dxbc_2), NULL, &e->full_chroma));
    if (!e->full_source) TRY(ID3D11Device_CreateShaderResourceView(device, (ID3D11Resource *)e->shared_texture, NULL, &e->full_source));
    if (e->full_destination != destination || !e->full_y || !e->full_uv) {
        DROP(ID3D11RenderTargetView, e->full_y); DROP(ID3D11RenderTargetView, e->full_uv);
        e->full_destination = NULL;
        D3D11_RENDER_TARGET_VIEW_DESC view = {0};
        view.ViewDimension = D3D11_RTV_DIMENSION_TEXTURE2D;
        view.Format = DXGI_FORMAT_R8_UNORM;
        TRY(ID3D11Device_CreateRenderTargetView(device, (ID3D11Resource *)destination, &view, &e->full_y));
        view.Format = DXGI_FORMAT_R8G8_UNORM;
        TRY(ID3D11Device_CreateRenderTargetView(device, (ID3D11Resource *)destination, &view, &e->full_uv));
        e->full_destination = destination;
    }
    if (!e->full_geometry) {
        D3D11_BUFFER_DESC desc = {.ByteWidth=48, .Usage=D3D11_USAGE_DEFAULT, .BindFlags=D3D11_BIND_CONSTANT_BUFFER};
        TRY(ID3D11Device_CreateBuffer(device, &desc, NULL, &e->full_geometry));
    }
    if (!e->full_sampler) {
        D3D11_SAMPLER_DESC desc = {0};
        desc.Filter = D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT;
        desc.AddressU = desc.AddressV = desc.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
        desc.MaxLOD = D3D11_FLOAT32_MAX;
        TRY(ID3D11Device_CreateSamplerState(device, &desc, &e->full_sampler));
    }
    if (!e->full_raster) {
        D3D11_RASTERIZER_DESC desc = {0};
        desc.FillMode = D3D11_FILL_SOLID; desc.CullMode = D3D11_CULL_NONE; desc.DepthClipEnable = TRUE;
        TRY(ID3D11Device_CreateRasterizerState(device, &desc, &e->full_raster));
    }
    D3D11_TEXTURE2D_DESC source, target;
    ID3D11Texture2D_GetDesc(e->shared_texture, &source);
    ID3D11Texture2D_GetDesc(destination, &target);
    int sw = rotation == 90 || rotation == 270 ? source.Height : source.Width;
    int sh = rotation == 90 || rotation == 270 ? source.Width : source.Height;
    int left = 0, top = 0, right = o->width, bottom = o->height;
    if ((int64_t)sw * o->height > (int64_t)sh * o->width) {
        int height = (int)((int64_t)o->width * sh / sw) & ~1;
        top = (o->height-height)/2; bottom = top+height;
    } else {
        int width = (int)((int64_t)o->height * sw / sh) & ~1;
        left = (o->width-width)/2; right = left+width;
    }
    if (right <= left || bottom <= top) return E_INVALIDARG;
    float geometry[12] = {(float)left,(float)top,(float)right,(float)bottom, 1,0,0,0, 0,1,0,0};
    if (rotation == 90) { geometry[4]=0;geometry[5]=1;geometry[8]=-1;geometry[9]=0;geometry[10]=1; }
    if (rotation == 180) { geometry[4]=-1;geometry[6]=1;geometry[9]=-1;geometry[10]=1; }
    if (rotation == 270) { geometry[4]=0;geometry[5]=-1;geometry[6]=1;geometry[8]=1;geometry[9]=0; }
    hr = IDXGIKeyedMutex_AcquireSync(e->shared_mutex, 0, 1000);
    if (hr != S_OK) return FAILED(hr) ? hr : E_FAIL;
    ID3D11DeviceContext_UpdateSubresource(context, (ID3D11Resource *)e->full_geometry, 0, NULL, geometry, 0, 0);
    ID3D11DeviceContext_IASetInputLayout(context, NULL);
    ID3D11DeviceContext_IASetPrimitiveTopology(context, D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
    ID3D11DeviceContext_RSSetState(context, e->full_raster);
    ID3D11DeviceContext_VSSetShader(context, e->full_vertex, NULL, 0);
    ID3D11DeviceContext_GSSetShader(context, NULL, NULL, 0);
    ID3D11DeviceContext_OMSetBlendState(context, NULL, NULL, 0xffffffff);
    ID3D11DeviceContext_OMSetDepthStencilState(context, NULL, 0);
    ID3D11DeviceContext_PSSetConstantBuffers(context, 0, 1, &e->full_geometry);
    ID3D11DeviceContext_PSSetSamplers(context, 0, 1, &e->full_sampler);
    ID3D11DeviceContext_PSSetShaderResources(context, 0, 1, &e->full_source);
    D3D11_VIEWPORT viewport = {0,0,(float)target.Width,(float)target.Height,0,1};
    ID3D11DeviceContext_RSSetViewports(context, 1, &viewport);
    ID3D11DeviceContext_OMSetRenderTargets(context, 1, &e->full_y, NULL);
    ID3D11DeviceContext_PSSetShader(context, e->full_luma, NULL, 0);
    ID3D11DeviceContext_Draw(context, 3, 0);
    viewport.Width /= 2; viewport.Height /= 2;
    ID3D11DeviceContext_RSSetViewports(context, 1, &viewport);
    ID3D11DeviceContext_OMSetRenderTargets(context, 1, &e->full_uv, NULL);
    ID3D11DeviceContext_PSSetShader(context, e->full_chroma, NULL, 0);
    ID3D11DeviceContext_Draw(context, 3, 0);
    ID3D11DeviceContext_OMSetRenderTargets(context, 0, NULL, NULL);
    ID3D11ShaderResourceView *none = NULL;
    ID3D11DeviceContext_PSSetShaderResources(context, 0, 1, &none);
    return IDXGIKeyedMutex_ReleaseSync(e->shared_mutex, 0);
}

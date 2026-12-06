//go:build windows && cgo

#define COBJMACROS
#include "shared_surface_windows.h"
#include <d3d11.h>
#include "shared_texture_d3d.h"
#include <dxgi1_2.h>
#include <stdio.h>
#include <stdlib.h>

struct bk_shared_surface_device { ID3D11Device *device; };
bk_shared_surface_device *bk_shared_surface_open(uint64_t luid,char *error,size_t cap) {
    IDXGIFactory1 *factory=NULL;IDXGIAdapter1 *adapter=NULL;ID3D11Device *device=NULL;
    HRESULT hr=CreateDXGIFactory1(&IID_IDXGIFactory1,(void **)&factory);
    if(SUCCEEDED(hr))for(UINT i=0;;i++) {
        hr=IDXGIFactory1_EnumAdapters1(factory,i,&adapter);
        if(FAILED(hr))break;
        DXGI_ADAPTER_DESC1 d={0};hr=IDXGIAdapter1_GetDesc1(adapter,&d);
        uint64_t id=(uint64_t)(uint32_t)d.AdapterLuid.LowPart|((uint64_t)(uint32_t)d.AdapterLuid.HighPart<<32);
        if(SUCCEEDED(hr)&&!(d.Flags&DXGI_ADAPTER_FLAG_SOFTWARE)&&id==luid) {
            D3D_FEATURE_LEVEL levels[]={D3D_FEATURE_LEVEL_11_0,D3D_FEATURE_LEVEL_10_1,D3D_FEATURE_LEVEL_10_0};
            hr=D3D11CreateDevice((IDXGIAdapter *)adapter,D3D_DRIVER_TYPE_UNKNOWN,NULL,D3D11_CREATE_DEVICE_BGRA_SUPPORT,levels,3,D3D11_SDK_VERSION,&device,NULL,NULL);
            break;
        }
        IDXGIAdapter1_Release(adapter);adapter=NULL;
    }
    if(adapter)IDXGIAdapter1_Release(adapter);
    if(factory)IDXGIFactory1_Release(factory);
    if(!device){snprintf(error,cap,"shared GPU snapshot adapter: 0x%08lx",(unsigned long)hr);return NULL;}
    bk_shared_surface_device *p=malloc(sizeof(*p));
    if(!p){ID3D11Device_Release(device);return NULL;}
    p->device=device;return p;
}
void *bk_shared_surface_pin(bk_shared_surface_device *p,uintptr_t handle,int w,int h,int nv12,char *error,size_t cap) {
    ID3D11Texture2D *texture=NULL;
    HRESULT hr=bk_d3d_open_shared(p->device,handle,&IID_ID3D11Texture2D,(void **)&texture);
    if(FAILED(hr)){snprintf(error,cap,"shared GPU snapshot OpenSharedResource: 0x%08lx",(unsigned long)hr);return NULL;}
    if(SUCCEEDED(hr)) {
        D3D11_TEXTURE2D_DESC d;ID3D11Texture2D_GetDesc(texture,&d);
        if(d.Width!=(UINT)w||d.Height!=(UINT)h||d.ArraySize!=1||d.SampleDesc.Count!=1||
           !(d.MiscFlags&D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX)||
           (nv12?d.Format!=DXGI_FORMAT_NV12:(d.Format!=DXGI_FORMAT_B8G8R8A8_UNORM&&d.Format!=DXGI_FORMAT_R8G8B8A8_UNORM))){
            snprintf(error,cap,"shared GPU snapshot metadata: actual=%ux%u format=%u flags=%x array=%u samples=%u expected=%dx%d nv12=%d",d.Width,d.Height,d.Format,d.MiscFlags,d.ArraySize,d.SampleDesc.Count,w,h,nv12);
            ID3D11Texture2D_Release(texture);return NULL;
        }
    }
    if(FAILED(hr)){if(texture)ID3D11Texture2D_Release(texture);snprintf(error,cap,"shared GPU snapshot import: 0x%08lx",(unsigned long)hr);return NULL;}
    return texture;
}
void bk_shared_surface_unpin(void *p) { if(p)ID3D11Texture2D_Release((ID3D11Texture2D *)p); }
void bk_shared_surface_close(bk_shared_surface_device *p) { if(p){ID3D11Device_Release(p->device);free(p);} }

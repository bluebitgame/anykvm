#ifndef ANYKVM_SHARED_TEXTURE_D3D_H
#define ANYKVM_SHARED_TEXTURE_D3D_H
#include <stdint.h>
#include <d3d11_1.h>
// NT handles are process-local and must already have been duplicated into the
// consumer. Legacy DXGI identifiers remain untagged and are never CloseHandle'd.
#define BK_D3D_NT_HANDLE ((uintptr_t)(UINT64_C(1)<<63))
static HRESULT bk_d3d_open_shared(ID3D11Device *device,uintptr_t handle,REFIID iid,void **out) {
    if(handle&BK_D3D_NT_HANDLE) {
        ID3D11Device1 *device1=NULL;
        HRESULT hr=ID3D11Device_QueryInterface(device,&IID_ID3D11Device1,(void **)&device1);
        if(SUCCEEDED(hr)) {
            hr=ID3D11Device1_OpenSharedResource1(device1,(HANDLE)(handle&~BK_D3D_NT_HANDLE),iid,out);
            ID3D11Device1_Release(device1);
        }
        return hr;
    }
    return ID3D11Device_OpenSharedResource(device,(HANDLE)handle,iid,out);
}
#endif

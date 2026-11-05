#include <cassert>
#include <cstdint>
using UINT=uint32_t;using HRESULT=int32_t;
constexpr HRESULT S_OK=0,E_FAIL=-1;
#define FAILED(x) ((x)<0)
enum {D3D11_USAGE_DEFAULT=0,D3D11_BIND_SHADER_RESOURCE=1,D3D11_BIND_UNORDERED_ACCESS=2,
    D3D11_RESOURCE_MISC_BUFFER_STRUCTURED=4,D3D11_RESOURCE_MISC_BUFFER_ALLOW_RAW_VIEWS=8,
    D3D11_RESOURCE_MISC_DRAWINDIRECT_ARGS=16,DXGI_FORMAT_UNKNOWN=0,DXGI_FORMAT_R32_TYPELESS=1,
    D3D11_SRV_DIMENSION_BUFFER=0,D3D11_SRV_DIMENSION_BUFFEREX=1,D3D11_BUFFEREX_SRV_FLAG_RAW=1,
    D3D11_UAV_DIMENSION_BUFFER=0,D3D11_BUFFER_UAV_FLAG_RAW=1};
struct D3D11_BUFFER_DESC {UINT ByteWidth,Usage,BindFlags,MiscFlags,StructureByteStride;};
struct D3D11_SHADER_RESOURCE_VIEW_DESC {UINT Format,ViewDimension;struct {UINT FirstElement=0,NumElements=0,Flags=0;} BufferEx;struct {UINT FirstElement=0,NumElements=0;} Buffer;};
struct D3D11_UNORDERED_ACCESS_VIEW_DESC {UINT Format,ViewDimension;struct {UINT FirstElement=0,NumElements=0,Flags=0;} Buffer;};
struct ID3D11Buffer {D3D11_BUFFER_DESC desc;};
using ID3D11Resource=ID3D11Buffer;
struct ID3D11ShaderResourceView {};
struct ID3D11UnorderedAccessView {};
struct ID3D11Device {int fail=0;};
int live=0,allocations=0;
HRESULT ID3D11Device_CreateBuffer(ID3D11Device *d,const D3D11_BUFFER_DESC *desc,void *,ID3D11Buffer **out) {
    if(d->fail==1)return E_FAIL;*out=new ID3D11Buffer{*desc};live++;allocations++;return S_OK;
}
HRESULT ID3D11Device_CreateShaderResourceView(ID3D11Device *d,ID3D11Resource *b,const D3D11_SHADER_RESOURCE_VIEW_DESC *desc,ID3D11ShaderResourceView **out) {
    if(d->fail==2)return E_FAIL;
    bool structured=b->desc.MiscFlags&D3D11_RESOURCE_MISC_BUFFER_STRUCTURED;
    assert((structured?desc->Buffer.NumElements:desc->BufferEx.NumElements)==b->desc.ByteWidth/4);
    assert(desc->ViewDimension==(structured?D3D11_SRV_DIMENSION_BUFFER:D3D11_SRV_DIMENSION_BUFFEREX));
    *out=new ID3D11ShaderResourceView;live++;return S_OK;
}
HRESULT ID3D11Device_CreateUnorderedAccessView(ID3D11Device *d,ID3D11Resource *b,const D3D11_UNORDERED_ACCESS_VIEW_DESC *desc,ID3D11UnorderedAccessView **out) {
    if(d->fail==3)return E_FAIL;
    assert(desc->Buffer.NumElements==b->desc.ByteWidth/4);
    assert(desc->Buffer.Flags==(b->desc.MiscFlags&D3D11_RESOURCE_MISC_BUFFER_STRUCTURED?0:D3D11_BUFFER_UAV_FLAG_RAW));
    *out=new ID3D11UnorderedAccessView;live++;return S_OK;
}
void ID3D11Buffer_Release(ID3D11Buffer *p){delete p;live--;}
void ID3D11ShaderResourceView_Release(ID3D11ShaderResourceView *p){delete p;live--;}
void ID3D11UnorderedAccessView_Release(ID3D11UnorderedAccessView *p){delete p;live--;}
#include "../d3d_buffer.h"

int main() {
    ID3D11Device device;bk_d3d_buffer b={};
    UINT bind=D3D11_BIND_SHADER_RESOURCE|D3D11_BIND_UNORDERED_ACCESS,raw=D3D11_RESOURCE_MISC_BUFFER_ALLOW_RAW_VIEWS;
    assert(bk_d3d_buffer_reserve(&device,&b,4096,bind,raw,0)==S_OK&&live==3);
    auto original=b.buffer;int initial=allocations;
    assert(bk_d3d_buffer_reserve(&device,&b,1024,bind,raw,0)==S_OK&&b.buffer==original&&allocations==initial);
    // A failed growth at any COM stage retains the last usable allocation.
    for(int failure=1;failure<=3;failure++) {
        device.fail=failure;assert(FAILED(bk_d3d_buffer_reserve(&device,&b,8192,bind,raw,0)));
        assert(b.buffer==original&&b.bytes==4096&&live==3);
    }
    device.fail=0;
    assert(bk_d3d_buffer_reserve(&device,&b,1024,bind,raw,1)==S_OK&&b.bytes==1024&&live==3);
    bk_d3d_buffer_free(&b);assert(live==0&&!b.buffer&&!b.srv&&!b.uav&&!b.bytes);
    assert(bk_d3d_buffer_reserve(&device,&b,64,bind,D3D11_RESOURCE_MISC_BUFFER_STRUCTURED|D3D11_RESOURCE_MISC_DRAWINDIRECT_ARGS,0)==S_OK);
    assert(b.buffer->desc.StructureByteStride==4&&(b.buffer->desc.MiscFlags&D3D11_RESOURCE_MISC_DRAWINDIRECT_ARGS));
    bk_d3d_buffer_free(&b);assert(live==0);
}

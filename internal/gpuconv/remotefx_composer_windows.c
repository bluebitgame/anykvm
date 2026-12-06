//go:build windows && cgo

#define COBJMACROS
#include "remotefx_composer_windows.h"
#include <windows.h>
#include <d3d11.h>
#include <d3dcompiler.h>
#include <dxgi1_2.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#ifdef BK_PROGRESSIVE_PRECOMPILED
#include "remotefx_compose_dxbc.h"
#endif
#define DROP(t,p) do{if(p){t##_Release(p);(p)=NULL;}}while(0)
#define TRY(call) do{hr=(call);if(FAILED(hr))goto done;}while(0)
#define RFX_MAX_SURFACES (4096+4+1)
#define RFX_BATCH_TILES 512
#define RFX_ATLAS_COLUMNS 16
#define RFX_ATLAS_WIDTH (RFX_ATLAS_COLUMNS*64)
#define RFX_ATLAS_HEIGHT ((RFX_BATCH_TILES/RFX_ATLAS_COLUMNS)*64)

typedef struct {
    unsigned id; int width,height,valid;
    ID3D11Texture2D *rgb;
    ID3D11ShaderResourceView *color;
    ID3D11RenderTargetView *target;
    ID3D11Texture2D *next_rgb;
    ID3D11ShaderResourceView *next_color;
    ID3D11RenderTargetView *next_target;
    ID3D11Texture2D *depth,*pixels;
    ID3D11DepthStencilView *depth_view;
    ID3D11ShaderResourceView *pixel_view;
    int drawing_frame;
} rfx_surface;
typedef struct {
    ID3D11Texture2D *texture;
    ID3D11RenderTargetView *target;
    IDXGIKeyedMutex *mutex;
    HANDLE handle; int width,height;
} rfx_snapshot;
typedef struct {int bounds[4],offset[4];} rfx_tile_rect;
typedef struct {
    rfx_surface *surface;
    unsigned count,height;
    int16_t *pixels;
    rfx_tile_rect rects[RFX_BATCH_TILES];
    ID3D11Texture2D *texture;
    ID3D11ShaderResourceView *planes,*rect_view;
    ID3D11Buffer *rect_buffer;
} rfx_tile_batch;
struct bk_rfx_gpu {
    LONG refs;
    ID3D11Device *device; ID3D11DeviceContext *context;
    ID3D11VertexShader *vertex,*tile_vertex;
    ID3D11PixelShader *yuv,*copy_pixels,*solid_pixels,*cursor[3];
    ID3D11PixelShader *bound_pixel;
    int bound_blend,geometry_values[8],viewport_width,viewport_height;
    ID3D11Buffer *geometry;
    ID3D11RasterizerState *raster;
    ID3D11BlendState *blend;
    ID3D11DepthStencilState *depth_update,*depth_copy,*depth_background;
    int in_frame,bound_depth;
    ID3D11Texture2D *pointer,*mask;
    ID3D11ShaderResourceView *pointer_view,*mask_view;
    int pointer_width,pointer_height,pointer_mode;
    uint64_t adapter; unsigned vendor;
    rfx_surface surfaces[RFX_MAX_SURFACES],*current;
    rfx_snapshot snapshots[4];
    rfx_tile_batch tiles;
    char error[1024];
};
typedef HRESULT (WINAPI *rfx_compile)(LPCVOID,SIZE_T,LPCSTR,const D3D_SHADER_MACRO *,ID3DInclude *,LPCSTR,LPCSTR,UINT,UINT,ID3DBlob **,ID3DBlob **);

static int failure(bk_rfx_gpu *p,HRESULT hr,const char *stage) {
    snprintf(p->error,sizeof(p->error),"RemoteFX GPU %s: 0x%08lx",stage,(unsigned long)hr);return -1;
}
const char *bk_rfx_gpu_error(bk_rfx_gpu *p){return p?p->error:"RemoteFX GPU unavailable";}
uint64_t bk_rfx_gpu_adapter(bk_rfx_gpu *p){return p->adapter;}
 unsigned bk_rfx_gpu_vendor(bk_rfx_gpu *p){return p->vendor;}
static void surface_free(rfx_surface *s) {
    DROP(ID3D11ShaderResourceView,s->color);
    DROP(ID3D11ShaderResourceView,s->next_color);DROP(ID3D11RenderTargetView,s->next_target);DROP(ID3D11Texture2D,s->next_rgb);
    DROP(ID3D11DepthStencilView,s->depth_view);DROP(ID3D11Texture2D,s->depth);
    DROP(ID3D11ShaderResourceView,s->pixel_view);DROP(ID3D11Texture2D,s->pixels);
    DROP(ID3D11RenderTargetView,s->target);DROP(ID3D11Texture2D,s->rgb);
    memset(s,0,sizeof(*s));
}
static void snapshot_free(rfx_snapshot *s) {
    DROP(IDXGIKeyedMutex,s->mutex);DROP(ID3D11RenderTargetView,s->target);DROP(ID3D11Texture2D,s->texture);
    memset(s,0,sizeof(*s));
}
void bk_rfx_gpu_release(bk_rfx_gpu *p) {
    if(!p || InterlockedDecrement(&p->refs))return;
    for(unsigned i=0;i<RFX_MAX_SURFACES;i++)surface_free(&p->surfaces[i]);
    for(unsigned i=0;i<4;i++)snapshot_free(&p->snapshots[i]);
    DROP(ID3D11ShaderResourceView,p->tiles.planes);DROP(ID3D11Texture2D,p->tiles.texture);
    DROP(ID3D11ShaderResourceView,p->tiles.rect_view);DROP(ID3D11Buffer,p->tiles.rect_buffer);
    free(p->tiles.pixels);
    DROP(ID3D11ShaderResourceView,p->pointer_view);DROP(ID3D11ShaderResourceView,p->mask_view);
    DROP(ID3D11Texture2D,p->pointer);DROP(ID3D11Texture2D,p->mask);
    DROP(ID3D11VertexShader,p->vertex);DROP(ID3D11VertexShader,p->tile_vertex);DROP(ID3D11PixelShader,p->yuv);DROP(ID3D11PixelShader,p->copy_pixels);
    DROP(ID3D11PixelShader,p->solid_pixels);
    for(unsigned i=0;i<3;i++)DROP(ID3D11PixelShader,p->cursor[i]);
    DROP(ID3D11BlendState,p->blend);DROP(ID3D11RasterizerState,p->raster);DROP(ID3D11Buffer,p->geometry);
    DROP(ID3D11DepthStencilState,p->depth_update);DROP(ID3D11DepthStencilState,p->depth_copy);DROP(ID3D11DepthStencilState,p->depth_background);
    DROP(ID3D11DeviceContext,p->context);DROP(ID3D11Device,p->device);free(p);
}
void bk_rfx_gpu_close(bk_rfx_gpu *p){bk_rfx_gpu_release(p);}
static rfx_surface *find_surface(bk_rfx_gpu *p,unsigned id) {
    for(unsigned i=0;i<RFX_MAX_SURFACES;i++)if(p->surfaces[i].valid && p->surfaces[i].id==id)return &p->surfaces[i];
    return NULL;
}
static void unbind(bk_rfx_gpu *p) {
    ID3D11ShaderResourceView *empty[4]={0};
    ID3D11DeviceContext_PSSetShaderResources(p->context,0,4,empty);
    ID3D11DeviceContext_OMSetRenderTargets(p->context,0,NULL,NULL);
}
static void target_viewport(bk_rfx_gpu *p,int width,int height) {
    if(p->viewport_width==width&&p->viewport_height==height)return;
    D3D11_VIEWPORT viewport={0,0,(FLOAT)width,(FLOAT)height,0,1};
    ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);
    p->viewport_width=width;p->viewport_height=height;
}
enum { DRAW_RAW, DRAW_UPDATE, DRAW_COPY, DRAW_BACKGROUND, DRAW_MATERIALIZE };
static int draw(bk_rfx_gpu *p,ID3D11RenderTargetView *target,ID3D11DepthStencilView *depth,ID3D11PixelShader *shader,int left,int top,int right,int bottom,int blend,int mode) {
    D3D11_MAPPED_SUBRESOURCE mapped;
    HRESULT hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)p->geometry,0,D3D11_MAP_WRITE_DISCARD,0,&mapped);
    if(FAILED(hr))return failure(p,hr,"rectangle geometry discard map");
    float rect[]={2.0f*left/p->viewport_width-1,1-2.0f*top/p->viewport_height,
                  2.0f*right/p->viewport_width-1,1-2.0f*bottom/p->viewport_height};
    memcpy(mapped.pData,p->geometry_values,sizeof(p->geometry_values));
    memcpy((char *)mapped.pData+sizeof(p->geometry_values),rect,sizeof(rect));
    float z[]={mode==DRAW_COPY?0.5f:mode>=DRAW_BACKGROUND?0.75f:0,0,0,0};
    memcpy((char *)mapped.pData+48,z,sizeof(z));
    ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)p->geometry,0);
    if(p->bound_pixel!=shader){ID3D11DeviceContext_PSSetShader(p->context,shader,NULL,0);p->bound_pixel=shader;}
    ID3D11DeviceContext_OMSetRenderTargets(p->context,1,&target,depth);
    int depth_mode=depth?mode:0;
    if(p->bound_depth!=depth_mode){
        ID3D11DeviceContext_OMSetDepthStencilState(p->context,depth_mode==DRAW_UPDATE?p->depth_update:depth_mode==DRAW_COPY?p->depth_copy:depth_mode?p->depth_background:NULL,0);
        p->bound_depth=depth_mode;
    }
    if(p->bound_blend!=blend){ID3D11DeviceContext_OMSetBlendState(p->context,blend?p->blend:NULL,NULL,~0u);p->bound_blend=blend;}
    ID3D11DeviceContext_Draw(p->context,mode==DRAW_BACKGROUND?3:6,0);unbind(p);return 0;
}
bk_rfx_gpu *bk_rfx_gpu_new(const char *source,size_t bytes,char *error,size_t cap) {
    bk_rfx_gpu *p=calloc(1,sizeof(*p));if(!p)return NULL;p->refs=1;
    HRESULT hr=E_FAIL;IDXGIDevice *dxgi=NULL;IDXGIAdapter *adapter=NULL;HMODULE library=NULL;
    D3D_FEATURE_LEVEL levels[]={D3D_FEATURE_LEVEL_11_0,D3D_FEATURE_LEVEL_10_1,D3D_FEATURE_LEVEL_10_0};
    TRY(D3D11CreateDevice(NULL,D3D_DRIVER_TYPE_HARDWARE,NULL,D3D11_CREATE_DEVICE_BGRA_SUPPORT,levels,3,D3D11_SDK_VERSION,&p->device,NULL,&p->context));
    TRY(ID3D11Device_QueryInterface(p->device,&IID_IDXGIDevice,(void **)&dxgi));TRY(IDXGIDevice_GetAdapter(dxgi,&adapter));
    DXGI_ADAPTER_DESC desc;TRY(IDXGIAdapter_GetDesc(adapter,&desc));p->vendor=desc.VendorId;
    p->adapter=(uint64_t)(uint32_t)desc.AdapterLuid.LowPart|((uint64_t)(uint32_t)desc.AdapterLuid.HighPart<<32);
    const char *entries[]={"vertex","yuv","cursorAlpha","cursorPremult","cursorROP","copyPixels","solidPixels","tileVertex"};
#ifndef BK_PROGRESSIVE_PRECOMPILED
    library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    rfx_compile compile=library?(rfx_compile)(void *)GetProcAddress(library,"D3DCompile"):NULL;
    if(!compile){hr=E_NOINTERFACE;goto done;}
#endif
    for(unsigned i=0;i<8;i++) {
        const void *code=NULL;size_t length=0;ID3DBlob *blob=NULL,*messages=NULL;
#ifdef BK_PROGRESSIVE_PRECOMPILED
        (void)source;(void)bytes;
        code=bk_rfx_compose_dxbc_stages[i].bytes;length=bk_rfx_compose_dxbc_stages[i].size;
#else
        hr=compile(source,bytes,"anykvm-remotefx-composition",NULL,NULL,entries[i],i==0||i==7?"vs_4_0":"ps_4_0",D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&blob,&messages);
        if(FAILED(hr)) {
            snprintf(error,cap,"RemoteFX GPU shader %s: %.*s",entries[i],messages?(int)ID3D10Blob_GetBufferSize(messages):0,messages?(const char *)ID3D10Blob_GetBufferPointer(messages):"");
            DROP(ID3D10Blob,blob);DROP(ID3D10Blob,messages);goto done;
        }
        code=ID3D10Blob_GetBufferPointer(blob);length=ID3D10Blob_GetBufferSize(blob);
#endif
        if(i==0||i==7)hr=ID3D11Device_CreateVertexShader(p->device,code,length,NULL,i?&p->tile_vertex:&p->vertex);
        else hr=ID3D11Device_CreatePixelShader(p->device,code,length,NULL,i==1?&p->yuv:i==5?&p->copy_pixels:i==6?&p->solid_pixels:&p->cursor[i-2]);
        DROP(ID3D10Blob,blob);DROP(ID3D10Blob,messages);if(FAILED(hr))goto done;
    }
    D3D11_BUFFER_DESC buffer={0};buffer.ByteWidth=64;buffer.Usage=D3D11_USAGE_DYNAMIC;buffer.BindFlags=D3D11_BIND_CONSTANT_BUFFER;buffer.CPUAccessFlags=D3D11_CPU_ACCESS_WRITE;
    TRY(ID3D11Device_CreateBuffer(p->device,&buffer,NULL,&p->geometry));
    D3D11_RASTERIZER_DESC raster={0};raster.FillMode=D3D11_FILL_SOLID;raster.CullMode=D3D11_CULL_NONE;raster.DepthClipEnable=TRUE;
    TRY(ID3D11Device_CreateRasterizerState(p->device,&raster,&p->raster));
    D3D11_BLEND_DESC blend={0};blend.RenderTarget[0].BlendEnable=TRUE;
    blend.RenderTarget[0].SrcBlend=D3D11_BLEND_ONE;blend.RenderTarget[0].DestBlend=D3D11_BLEND_INV_SRC_ALPHA;blend.RenderTarget[0].BlendOp=D3D11_BLEND_OP_ADD;
    blend.RenderTarget[0].SrcBlendAlpha=D3D11_BLEND_ONE;blend.RenderTarget[0].DestBlendAlpha=D3D11_BLEND_INV_SRC_ALPHA;blend.RenderTarget[0].BlendOpAlpha=D3D11_BLEND_OP_ADD;blend.RenderTarget[0].RenderTargetWriteMask=15;
    TRY(ID3D11Device_CreateBlendState(p->device,&blend,&p->blend));
    D3D11_DEPTH_STENCIL_DESC depth={0};depth.DepthEnable=TRUE;depth.DepthWriteMask=D3D11_DEPTH_WRITE_MASK_ALL;depth.DepthFunc=D3D11_COMPARISON_LESS_EQUAL;
    TRY(ID3D11Device_CreateDepthStencilState(p->device,&depth,&p->depth_update));
    depth.DepthFunc=D3D11_COMPARISON_LESS;
    TRY(ID3D11Device_CreateDepthStencilState(p->device,&depth,&p->depth_copy));
    depth.DepthWriteMask=D3D11_DEPTH_WRITE_MASK_ZERO;
    TRY(ID3D11Device_CreateDepthStencilState(p->device,&depth,&p->depth_background));
    /* This immediate context is private to the compositor. Fixed raster state
     * and the shared geometry binding survive resource unbinding between draws. */
    ID3D11DeviceContext_RSSetState(p->context,p->raster);ID3D11DeviceContext_IASetInputLayout(p->context,NULL);
    ID3D11DeviceContext_IASetPrimitiveTopology(p->context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
    ID3D11DeviceContext_VSSetShader(p->context,p->vertex,NULL,0);
    ID3D11DeviceContext_VSSetConstantBuffers(p->context,0,1,&p->geometry);
    ID3D11DeviceContext_PSSetConstantBuffers(p->context,0,1,&p->geometry);
    ID3D11DeviceContext_OMSetBlendState(p->context,NULL,NULL,~0u);
done:
    DROP(IDXGIAdapter,adapter);DROP(IDXGIDevice,dxgi);if(library)FreeLibrary(library);
    if(FAILED(hr)){if(!error[0])snprintf(error,cap,"RemoteFX GPU initialization: 0x%08lx",(unsigned long)hr);bk_rfx_gpu_release(p);return NULL;}return p;
}
#include "remotefx_tile_batch_windows.inc"

int bk_rfx_gpu_surface(bk_rfx_gpu *p,unsigned id,int w,int h) {
    if(w<1||h<1||w>8192||h>8192||(uint64_t)w*h>16u<<20)return failure(p,E_INVALIDARG,"surface dimensions");
    if(flush_tiles(p))return -1;
    rfx_surface *s=find_surface(p,id);if(s&&s->width==w&&s->height==h)return 0;
    if(!s)for(unsigned i=0;i<RFX_MAX_SURFACES;i++)if(!p->surfaces[i].valid){s=&p->surfaces[i];break;}
    if(!s)return failure(p,E_OUTOFMEMORY,"surface count");surface_free(s);
    HRESULT hr=S_OK;D3D11_TEXTURE2D_DESC d={0};d.Width=w;d.Height=h;d.MipLevels=d.ArraySize=d.SampleDesc.Count=1;d.Format=DXGI_FORMAT_B8G8R8A8_UNORM;d.BindFlags=D3D11_BIND_SHADER_RESOURCE|D3D11_BIND_RENDER_TARGET;
    TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&s->rgb));TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)s->rgb,NULL,&s->color));TRY(ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource *)s->rgb,NULL,&s->target));
    FLOAT black[]={0,0,0,1};ID3D11DeviceContext_ClearRenderTargetView(p->context,s->target,black);
    s->width=w;s->height=h;s->id=id;s->valid=1;
done:if(FAILED(hr)){surface_free(s);return failure(p,hr,"create surface");}return 0;
}
void bk_rfx_gpu_delete(bk_rfx_gpu *p,unsigned id){if(flush_tiles(p))return;rfx_surface *s=find_surface(p,id);if(s){if(p->current==s)p->current=NULL;surface_free(s);}}
static int start_surface_frame(bk_rfx_gpu *p,rfx_surface *s) {
    if(s->drawing_frame)return 0;
    HRESULT hr=S_OK;
    if(!s->next_rgb){
        D3D11_TEXTURE2D_DESC desc;ID3D11Texture2D_GetDesc(s->rgb,&desc);
        TRY(ID3D11Device_CreateTexture2D(p->device,&desc,NULL,&s->next_rgb));
        TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)s->next_rgb,NULL,&s->next_color));
        TRY(ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource *)s->next_rgb,NULL,&s->next_target));
        desc.Format=DXGI_FORMAT_D16_UNORM;desc.BindFlags=D3D11_BIND_DEPTH_STENCIL;
        TRY(ID3D11Device_CreateTexture2D(p->device,&desc,NULL,&s->depth));
        TRY(ID3D11Device_CreateDepthStencilView(p->device,(ID3D11Resource *)s->depth,NULL,&s->depth_view));
    }
    unbind(p);
    ID3D11Texture2D *rgb=s->rgb;s->rgb=s->next_rgb;s->next_rgb=rgb;
    ID3D11ShaderResourceView *color=s->color;s->color=s->next_color;s->next_color=color;
    ID3D11RenderTargetView *target=s->target;s->target=s->next_target;s->next_target=target;
    ID3D11DeviceContext_ClearDepthStencilView(p->context,s->depth_view,D3D11_CLEAR_DEPTH,1,0);
    s->drawing_frame=1;return 0;
done:
    DROP(ID3D11Texture2D,s->depth);DROP(ID3D11DepthStencilView,s->depth_view);
    DROP(ID3D11RenderTargetView,s->next_target);DROP(ID3D11ShaderResourceView,s->next_color);DROP(ID3D11Texture2D,s->next_rgb);
    return failure(p,hr,"frame color/depth targets");
}
static int prepare_surface(bk_rfx_gpu *p,rfx_surface *s) {
    if(p->in_frame&&s->id<0x10000&&start_surface_frame(p,s))return -1;
    target_viewport(p,s->width,s->height);return 0;
}
int bk_rfx_gpu_start_frame(bk_rfx_gpu *p) {
    if(p->in_frame)return failure(p,E_INVALIDARG,"nested graphics frame");
    if(flush_tiles(p))return -1;
    p->in_frame=1;return 0;
}
int bk_rfx_gpu_begin(bk_rfx_gpu *p,unsigned id){
    p->error[0]=0;rfx_surface *s=find_surface(p,id);
    if(!s)return failure(p,E_INVALIDARG,"upload surface");
    if(p->tiles.surface!=s&&flush_tiles(p))return -1;
    p->current=s;
    return prepare_surface(p,p->current);
}
static int upload_tile(void *context,const int16_t *planes,unsigned x,unsigned y,unsigned left,unsigned top,unsigned right,unsigned bottom) {
    return queue_tile16(context,planes,x,y,left,top,right,bottom);
}
uintptr_t bk_rfx_gpu_upload_function(void){return (uintptr_t)(void *)upload_tile;}
static int upload_tile32(void *context,const int32_t *planes,unsigned x,unsigned y,unsigned left,unsigned top,unsigned right,unsigned bottom) {
    return queue_tile32(context,planes,x,y,left,top,right,bottom);
}
uintptr_t bk_rfx_gpu_upload32_function(void){return (uintptr_t)(void *)upload_tile32;}
int bk_rfx_gpu_planes32(bk_rfx_gpu *p,unsigned id,const int32_t *planes,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b){
    if(bk_rfx_gpu_begin(p,id))return -1;return upload_tile32(p,planes,x,y,l,t,r,b)?0:-1;
}
int bk_rfx_gpu_planes(bk_rfx_gpu *p,unsigned id,const int16_t *planes,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b) {
    if(bk_rfx_gpu_begin(p,id))return -1;
    return upload_tile(p,planes,x,y,l,t,r,b)?0:-1;
}
int bk_rfx_gpu_pixels(bk_rfx_gpu *p,unsigned id,int x,int y,int w,int h,const uint8_t *pixels,size_t bytes) {
    if(flush_tiles(p))return -1;
    rfx_surface *s=find_surface(p,id);
    if(!s||!pixels||x<0||y<0||w<1||h<1||x+w>s->width||y+h>s->height||bytes!=(size_t)w*h*4)return failure(p,E_INVALIDARG,"pixel rectangle");
    if(prepare_surface(p,s))return -1;
    unbind(p);D3D11_BOX box={x,y,0,x+w,y+h,1};
    if(!s->drawing_frame){ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)s->rgb,0,&box,pixels,w*4,0);return 0;}
    if(!s->pixels){
        D3D11_TEXTURE2D_DESC desc;ID3D11Texture2D_GetDesc(s->rgb,&desc);desc.BindFlags=D3D11_BIND_SHADER_RESOURCE;
        HRESULT hr=ID3D11Device_CreateTexture2D(p->device,&desc,NULL,&s->pixels);
        if(SUCCEEDED(hr))hr=ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)s->pixels,NULL,&s->pixel_view);
        if(FAILED(hr)){DROP(ID3D11ShaderResourceView,s->pixel_view);DROP(ID3D11Texture2D,s->pixels);return failure(p,hr,"pixel upload texture");}
    }
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)s->pixels,0,&box,pixels,w*4,0);
    int geometry[]={x,y,w,h,x,y,0,0};memcpy(p->geometry_values,geometry,sizeof(geometry));
    ID3D11DeviceContext_PSSetShaderResources(p->context,3,1,&s->pixel_view);
    return draw(p,s->target,s->depth_view,p->copy_pixels,x,y,x+w,y+h,0,DRAW_UPDATE);
}
int bk_rfx_gpu_fill(bk_rfx_gpu *p,unsigned id,int x,int y,int w,int h,uint32_t color) {
    if(flush_tiles(p))return -1;
    rfx_surface *s=find_surface(p,id);if(!s||x<0||y<0||w<1||h<1||x+w>s->width||y+h>s->height)return failure(p,E_INVALIDARG,"fill rectangle");
    if(prepare_surface(p,s))return -1;
    unbind(p);memcpy(p->geometry_values,&color,sizeof(color));
    return draw(p,s->target,s->drawing_frame?s->depth_view:NULL,p->solid_pixels,x,y,x+w,y+h,0,DRAW_UPDATE);
}
static void set_geometry(bk_rfx_gpu *p,const int *geometry) {
    memcpy(p->geometry_values,geometry,sizeof(p->geometry_values));
}
static int sample_copy(bk_rfx_gpu *p,ID3D11ShaderResourceView *source,ID3D11RenderTargetView *target,ID3D11DepthStencilView *depth,int x,int y,int w,int h,int dx,int dy,int mode) {
    int geometry[]={x,y,w,h,dx,dy,0,0};unbind(p);
    set_geometry(p,geometry);
    ID3D11DeviceContext_PSSetShaderResources(p->context,3,1,&source);
    return draw(p,target,depth,p->copy_pixels,dx,dy,dx+w,dy+h,0,mode);
}
static int finish_surface_frame(bk_rfx_gpu *p,rfx_surface *s) {
    if(!s->drawing_frame)return 0;
    target_viewport(p,s->width,s->height);
    /* One fullscreen triangle fills only untouched pixels. Depth is read-only
     * here so cache snapshots can materialize holes without claiming them. */
    if(sample_copy(p,s->next_color,s->target,s->depth_view,0,0,s->width*2,s->height*2,0,0,DRAW_BACKGROUND))return -1;
    s->drawing_frame=0;return 0;
}
int bk_rfx_gpu_end_frame(bk_rfx_gpu *p) {
    if(!p->in_frame)return failure(p,E_INVALIDARG,"graphics frame not started");
    if(flush_tiles(p))return -1;
    for(unsigned i=0;i<RFX_MAX_SURFACES;i++)if(p->surfaces[i].valid&&finish_surface_frame(p,&p->surfaces[i]))return -1;
    p->in_frame=0;return 0;
}
int bk_rfx_gpu_copy_regions(bk_rfx_gpu *p,unsigned from,unsigned to,int x,int y,int w,int h,const bk_rfx_point *points,size_t count) {
    if(flush_tiles(p))return -1;
    rfx_surface *a=find_surface(p,from),*b=find_surface(p,to);
    if(!a||!b||x<0||y<0||w<1||h<1||x>a->width-w||y>a->height-h||count>65535||(count&&!points))return failure(p,E_INVALIDARG,"sampled copy source");
    for(size_t i=0;i<count;i++)if(points[i].x<0||points[i].y<0||points[i].x>b->width-w||points[i].y>b->height-h)return failure(p,E_INVALIDARG,"sampled copy destination");
    if(!count)return 0;
    int implicit=!p->in_frame&&a==b;
    if(implicit&&start_surface_frame(p,b))return -1;
    if(prepare_surface(p,b))return -1;
    ID3D11ShaderResourceView *source=a->drawing_frame?a->next_color:a->color;
    int mode=from<0x10000&&!implicit?DRAW_COPY:DRAW_UPDATE;
    /* Reverse destinations with strict depth so the last destination in one
     * command wins overlaps, while later frame Copy commands keep coverage. */
    for(size_t n=0;n<count;n++){
        size_t i=mode==DRAW_COPY?count-1-n:n;
        if(sample_copy(p,source,b->target,b->drawing_frame?b->depth_view:NULL,x,y,w,h,points[i].x,points[i].y,mode))return -1;
    }
    if(implicit&&finish_surface_frame(p,b))return -1;
    HRESULT hr=ID3D11Device_GetDeviceRemovedReason(p->device);return FAILED(hr)?failure(p,hr,"sampled copy draw"):0;
}
int bk_rfx_gpu_copy(bk_rfx_gpu *p,unsigned from,unsigned to,int x,int y,int w,int h,int dx,int dy) {
    bk_rfx_point point={dx,dy};return bk_rfx_gpu_copy_regions(p,from,to,x,y,w,h,&point,1);
}
int bk_rfx_gpu_store(bk_rfx_gpu *p,unsigned from,unsigned cache,int x,int y,int w,int h) {
    if(flush_tiles(p))return -1;
    rfx_surface *a=find_surface(p,from),*b=find_surface(p,cache);
    if(!a||!b||a==b||x<0||y<0||w<1||h<1||x>a->width-w||y>a->height-h||w>b->width||h>b->height)return failure(p,E_INVALIDARG,"cache snapshot rectangle");
    if(a->drawing_frame){
        target_viewport(p,a->width,a->height);
        if(sample_copy(p,a->next_color,a->target,a->depth_view,x,y,w,h,x,y,DRAW_MATERIALIZE))return -1;
    }
    unbind(p);D3D11_BOX box={x,y,0,x+w,y+h,1};
    ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource *)b->rgb,0,0,0,0,(ID3D11Resource *)a->rgb,0,&box);
    return 0;
}
int bk_rfx_gpu_cursor(bk_rfx_gpu *p,const uint8_t *pixels,const uint8_t *mask,int w,int h,int premult) {
    if(!pixels||w<1||h<1){p->pointer_width=p->pointer_height=0;return 0;}
    if(w>384||h>384)return failure(p,E_INVALIDARG,"cursor dimensions");
    unbind(p);DROP(ID3D11ShaderResourceView,p->pointer_view);DROP(ID3D11ShaderResourceView,p->mask_view);DROP(ID3D11Texture2D,p->pointer);DROP(ID3D11Texture2D,p->mask);
    HRESULT hr=S_OK;D3D11_TEXTURE2D_DESC d={0};d.Width=w;d.Height=h;d.MipLevels=d.ArraySize=d.SampleDesc.Count=1;d.Usage=D3D11_USAGE_IMMUTABLE;d.Format=DXGI_FORMAT_B8G8R8A8_UNORM;d.BindFlags=D3D11_BIND_SHADER_RESOURCE;
    D3D11_SUBRESOURCE_DATA data={pixels,(UINT)w*4,0};TRY(ID3D11Device_CreateTexture2D(p->device,&d,&data,&p->pointer));TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)p->pointer,NULL,&p->pointer_view));
    if(mask){d.Format=DXGI_FORMAT_R8_UINT;data.pSysMem=mask;data.SysMemPitch=w;TRY(ID3D11Device_CreateTexture2D(p->device,&d,&data,&p->mask));TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)p->mask,NULL,&p->mask_view));}
    p->pointer_width=w;p->pointer_height=h;p->pointer_mode=mask?2:premult?1:0;
done:return FAILED(hr)?failure(p,hr,"cursor upload"):0;
}
uintptr_t bk_rfx_gpu_snapshot(bk_rfx_gpu *p,unsigned slot,unsigned id,int w,int h,int ox,int oy,int cx,int cy) {
    if(flush_tiles(p))return 0;
    rfx_surface *source=find_surface(p,id);if(slot>=4||!source||w<1||h<1||w>8192||h>8192||ox<0||oy<0||ox+source->width>w||oy+source->height>h){failure(p,E_INVALIDARG,"snapshot geometry");return 0;}
    rfx_snapshot *s=&p->snapshots[slot];HRESULT hr=S_OK;IDXGIResource *resource=NULL;
    if(!s->texture||s->width!=w||s->height!=h) {
        snapshot_free(s);D3D11_TEXTURE2D_DESC d={0};d.Width=w;d.Height=h;d.MipLevels=d.ArraySize=d.SampleDesc.Count=1;d.Format=DXGI_FORMAT_B8G8R8A8_UNORM;d.Usage=D3D11_USAGE_DEFAULT;d.BindFlags=D3D11_BIND_RENDER_TARGET|D3D11_BIND_SHADER_RESOURCE;d.MiscFlags=D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX;
        TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&s->texture));TRY(ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource *)s->texture,NULL,&s->target));
        TRY(ID3D11Texture2D_QueryInterface(s->texture,&IID_IDXGIKeyedMutex,(void **)&s->mutex));TRY(ID3D11Texture2D_QueryInterface(s->texture,&IID_IDXGIResource,(void **)&resource));TRY(IDXGIResource_GetSharedHandle(resource,&s->handle));s->width=w;s->height=h;
    }
    hr=IDXGIKeyedMutex_AcquireSync(s->mutex,0,1000);if(hr!=S_OK){if(SUCCEEDED(hr))hr=E_FAIL;goto done;}
    target_viewport(p,w,h);
    unbind(p);FLOAT black[]={0,0,0,1};ID3D11DeviceContext_ClearRenderTargetView(p->context,s->target,black);
    if(sample_copy(p,source->color,s->target,NULL,0,0,source->width,source->height,ox,oy,DRAW_RAW)){
        IDXGIKeyedMutex_ReleaseSync(s->mutex,0);hr=E_FAIL;goto done;
    }
    int left=cx<0?0:cx,top=cy<0?0:cy,right=cx+p->pointer_width,bottom=cy+p->pointer_height;if(right>w)right=w;if(bottom>h)bottom=h;
    if(p->pointer_width && right>left && bottom>top) {
        int geometry[]={cx,cy,p->pointer_width,p->pointer_height,ox,oy,source->width,source->height};
        set_geometry(p,geometry);
        ID3D11ShaderResourceView *views[]={p->pointer_view,p->mask_view,source->color};ID3D11DeviceContext_PSSetShaderResources(p->context,1,3,views);
        if(draw(p,s->target,NULL,p->cursor[p->pointer_mode],left,top,right,bottom,1,DRAW_RAW)){
            IDXGIKeyedMutex_ReleaseSync(s->mutex,0);hr=E_FAIL;goto done;
        }
    }
    ID3D11DeviceContext_Flush(p->context);hr=IDXGIKeyedMutex_ReleaseSync(s->mutex,0);
    if(SUCCEEDED(hr))InterlockedIncrement(&p->refs);
done:DROP(IDXGIResource,resource);if(FAILED(hr)){failure(p,hr,"snapshot");return 0;}return (uintptr_t)s->handle;
}
int bk_rfx_gpu_readback(bk_rfx_gpu *p,unsigned slot,uint8_t *pixels,size_t bytes) {
    if(slot>=4||!p->snapshots[slot].texture)return -1;rfx_snapshot *s=&p->snapshots[slot];if(bytes<(size_t)s->width*s->height*4)return -1;
    HRESULT hr=S_OK;ID3D11Texture2D *staging=NULL;D3D11_TEXTURE2D_DESC d;ID3D11Texture2D_GetDesc(s->texture,&d);d.Usage=D3D11_USAGE_STAGING;d.BindFlags=d.MiscFlags=0;d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&staging));hr=IDXGIKeyedMutex_AcquireSync(s->mutex,0,1000);if(hr!=S_OK){hr=E_FAIL;goto done;}
    ID3D11DeviceContext_CopyResource(p->context,(ID3D11Resource *)staging,(ID3D11Resource *)s->texture);D3D11_MAPPED_SUBRESOURCE map;hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)staging,0,D3D11_MAP_READ,0,&map);
    if(SUCCEEDED(hr)){for(int y=0;y<s->height;y++)memcpy(pixels+(size_t)y*s->width*4,(uint8_t *)map.pData+(size_t)y*map.RowPitch,s->width*4);ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)staging,0);}
    IDXGIKeyedMutex_ReleaseSync(s->mutex,0);
done:DROP(ID3D11Texture2D,staging);return FAILED(hr)?failure(p,hr,"diagnostic readback"):0;
}

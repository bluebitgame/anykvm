#define COBJMACROS
#include <windows.h>
#include <d3d11.h>
#include <d3dcompiler.h>
#include <stdio.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include "../dx10_tile_result.h"
#define CHECK(call) do{HRESULT checkHR=(call);if(FAILED(checkHR)){fprintf(stderr,"FAIL line %d HRESULT=%08lx\n",__LINE__,(unsigned long)checkHR);exit(1);}}while(0)
#define TRY(call) do{hr=(call);if(FAILED(hr))goto done;}while(0)
#define DROP(type,value) do{if(value){type##_Release(value);value=NULL;}}while(0)
#include "../progressive_dx10_metadata_probe.h"
static ID3D11Device *device;
static ID3D11DeviceContext *context;
static ID3D11VertexShader *vertex;
static ID3D11SamplerState *sampler;
static char *source;static size_t sourceBytes;
static ID3DBlob *compile(const char *entry,const char *profile,int gather){
 ID3DBlob *code=NULL,*messages=NULL;D3D_SHADER_MACRO macros[]={{"BK_DX10","1"},{"BK_DX10_METADATA_GATHER",gather?"1":"0"},{NULL,NULL}};
 HRESULT hr=D3DCompile(source,sourceBytes,"dx10-argb-regression",macros,NULL,entry,profile,D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
 if(FAILED(hr)){fprintf(stderr,"shader %s: %s\n",entry,messages?(const char*)ID3D10Blob_GetBufferPointer(messages):"");exit(1);}if(messages)ID3D10Blob_Release(messages);return code;
}
static ID3D11PixelShader *pixelShader(const char *entry,int gather){ID3DBlob *code=compile(entry,"ps_4_1",gather);ID3D11PixelShader *shader=NULL;CHECK(ID3D11Device_CreatePixelShader(device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&shader));ID3D10Blob_Release(code);return shader;}
static void draw(ID3D11PixelShader *shader,ID3D11RenderTargetView *target,UINT w,UINT h,UINT slot,ID3D11ShaderResourceView *input){
 ID3D11DeviceContext_ClearState(context);ID3D11DeviceContext_IASetPrimitiveTopology(context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);ID3D11DeviceContext_VSSetShader(context,vertex,NULL,0);ID3D11DeviceContext_PSSetShader(context,shader,NULL,0);
 if(input)ID3D11DeviceContext_PSSetShaderResources(context,slot,1,&input);ID3D11DeviceContext_PSSetSamplers(context,0,1,&sampler);
 ID3D11DeviceContext_OMSetRenderTargets(context,1,&target,NULL);D3D11_VIEWPORT viewport={.Width=(FLOAT)w,.Height=(FLOAT)h,.MinDepth=0,.MaxDepth=1};ID3D11DeviceContext_RSSetViewports(context,1,&viewport);ID3D11DeviceContext_Draw(context,3,0);ID3D11DeviceContext_ClearState(context);
}
static ID3D11Texture2D *staging(ID3D11Texture2D *input){D3D11_TEXTURE2D_DESC desc;ID3D11Texture2D_GetDesc(input,&desc);desc.BindFlags=0;desc.Usage=D3D11_USAGE_STAGING;desc.CPUAccessFlags=D3D11_CPU_ACCESS_READ;ID3D11Texture2D *copy=NULL;CHECK(ID3D11Device_CreateTexture2D(device,&desc,NULL,&copy));ID3D11DeviceContext_CopyResource(context,(ID3D11Resource*)copy,(ID3D11Resource*)input);return copy;}
static void ranks(ID3D11PixelShader *row,ID3D11PixelShader *global,UINT w,UINT h,UINT seed){
 const uint8_t codes[]={64,32,16,144,0,77,193};uint8_t *pixels=malloc((size_t)w*h*4);
 for(UINT i=0;i<w*h;i++){pixels[i*4]=codes[(i*3+seed)%7];pixels[i*4+1]=(uint8_t)(i*37+17);pixels[i*4+2]=(uint8_t)(255-i*13);pixels[i*4+3]=(uint8_t)(i*19+91);}
 D3D11_TEXTURE2D_DESC desc={.Width=w,.Height=h,.MipLevels=1,.ArraySize=1,.Format=DXGI_FORMAT_R8G8B8A8_UNORM,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE};D3D11_SUBRESOURCE_DATA data={.pSysMem=pixels,.SysMemPitch=w*4};
 ID3D11Texture2D *input=NULL,*targets[2]={0};ID3D11ShaderResourceView *inputView=NULL,*views[2]={0};ID3D11RenderTargetView *outputs[2]={0};
 CHECK(ID3D11Device_CreateTexture2D(device,&desc,&data,&input));CHECK(ID3D11Device_CreateShaderResourceView(device,(ID3D11Resource*)input,NULL,&inputView));desc.Format=DXGI_FORMAT_R32_UINT;desc.BindFlags=D3D11_BIND_RENDER_TARGET|D3D11_BIND_SHADER_RESOURCE;
 for(UINT i=0;i<2;i++){CHECK(ID3D11Device_CreateTexture2D(device,&desc,NULL,&targets[i]));CHECK(ID3D11Device_CreateShaderResourceView(device,(ID3D11Resource*)targets[i],NULL,&views[i]));CHECK(ID3D11Device_CreateRenderTargetView(device,(ID3D11Resource*)targets[i],NULL,&outputs[i]));}
 draw(row,outputs[0],w,h,8,inputView);draw(global,outputs[1],w,h,6,views[0]);ID3D11Texture2D *copy=staging(targets[1]);D3D11_MAPPED_SUBRESOURCE mapped;CHECK(ID3D11DeviceContext_Map(context,(ID3D11Resource*)copy,0,D3D11_MAP_READ,0,&mapped));UINT expected=0;
 for(UINT y=0;y<h;y++)for(UINT x=0;x<w;x++){expected+=(pixels[(y*w+x)*4]&64)!=0;UINT actual=((UINT*)((uint8_t*)mapped.pData+y*mapped.RowPitch))[x];if(actual!=expected){fprintf(stderr,"FAIL %ux%u at %u,%u actual=%u expected=%u\n",w,h,x,y,actual,expected);exit(1);}}
 ID3D11DeviceContext_Unmap(context,(ID3D11Resource*)copy,0);DROP(ID3D11Texture2D,copy);DROP(ID3D11ShaderResourceView,inputView);DROP(ID3D11Texture2D,input);for(UINT i=0;i<2;i++){DROP(ID3D11RenderTargetView,outputs[i]);DROP(ID3D11ShaderResourceView,views[i]);DROP(ID3D11Texture2D,targets[i]);}free(pixels);
}
int main(void){
 FILE *file=fopen("internal/gpuconv/shaders/progressive_dx10.hlsl","rb");if(!file)return 1;fseek(file,0,SEEK_END);long bytes=ftell(file);rewind(file);source=calloc((size_t)bytes+1024,1);if(fread(source,1,bytes,file)!=(size_t)bytes)return 1;fclose(file);
 strcat(source,"\nfloat4 resultFixture(float4 pos:SV_Position):SV_Target{return packTileResult(33u,float3(17,123,231));}\nuint zeroFixture(float4 pos:SV_Position):SV_Target{return 0;}\n");sourceBytes=strlen(source);
 D3D_FEATURE_LEVEL level;D3D_FEATURE_LEVEL levels[]={D3D_FEATURE_LEVEL_11_0,D3D_FEATURE_LEVEL_10_1};CHECK(D3D11CreateDevice(NULL,D3D_DRIVER_TYPE_HARDWARE,NULL,0,levels,2,D3D11_SDK_VERSION,&device,&level,&context));ID3DBlob *code=compile("fullscreen","vs_4_1",0);CHECK(ID3D11Device_CreateVertexShader(device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&vertex));ID3D10Blob_Release(code);
 D3D11_SAMPLER_DESC sampling={.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT,.AddressU=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressV=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressW=D3D11_TEXTURE_ADDRESS_CLAMP,.MaxLOD=D3D11_FLOAT32_MAX};CHECK(ID3D11Device_CreateSamplerState(device,&sampling,&sampler));
 ID3D11PixelShader *row[2]={pixelShader("prefixRow",0),pixelShader("prefixRow",1)},*global=pixelShader("prefixTile",0),*zero=pixelShader("zeroFixture",0);
 if(!dx10_metadata_gather_probe(device,context,vertex,row[1])){fputs("FAIL initialization Gather probe\n",stderr);return 1;}if(dx10_metadata_gather_probe(device,context,vertex,zero)){fputs("FAIL probe accepted broken shader\n",stderr);return 1;}
 const UINT dimensions[][2]={{1,1},{2,1},{3,2},{7,3},{31,4},{32,3}};for(UINT mode=0;mode<2;mode++)for(UINT i=0;i<6;i++)ranks(row[mode],global,dimensions[i][0],dimensions[i][1],i);
 D3D11_TEXTURE2D_DESC desc={.Width=1,.Height=1,.MipLevels=1,.ArraySize=1,.Format=DXGI_FORMAT_R8G8B8A8_UNORM,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_RENDER_TARGET};ID3D11Texture2D *result=NULL;ID3D11RenderTargetView *target=NULL;CHECK(ID3D11Device_CreateTexture2D(device,&desc,NULL,&result));CHECK(ID3D11Device_CreateRenderTargetView(device,(ID3D11Resource*)result,NULL,&target));ID3D11PixelShader *pack=pixelShader("resultFixture",0);draw(pack,target,1,1,0,NULL);ID3D11Texture2D *copy=staging(result);D3D11_MAPPED_SUBRESOURCE mapped;CHECK(ID3D11DeviceContext_Map(context,(ID3D11Resource*)copy,0,D3D11_MAP_READ,0,&mapped));uint32_t value=*(uint32_t*)mapped.pData;
 if(bk_dx10_result_flags(value)!=33 || bk_dx10_result_fill_bgr(value)!=0x117be7u){fprintf(stderr,"FAIL ARGB FillColor word=%08x decoded=%08x\n",value,bk_dx10_result_fill_bgr(value));return 1;}ID3D11DeviceContext_Unmap(context,(ID3D11Resource*)copy,0);
 printf("PASS: hardware FL%x ARGB/Gather and Load.r ranks, odd/even boundaries, FillColor decode, probe fallback\n",(unsigned)level);return 0;
}

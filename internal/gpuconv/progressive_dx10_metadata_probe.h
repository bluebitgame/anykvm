#ifndef BK_DX10_METADATA_PROBE_H
#define BK_DX10_METADATA_PROBE_H
// Capability bits on older drivers do not always match executable Gather
// behavior. Probe the selected shader once per stream, never in the frame loop.
static int dx10_metadata_gather_probe(ID3D11Device *device,ID3D11DeviceContext *context,ID3D11VertexShader *vertex,ID3D11PixelShader *gather) {
    enum {W=7,H=3};
    const uint8_t flags[W*H]={64,0,32,16,144,77,64, 0,64,0,64,32,144,64, 64,64,64,0,0,16,144};
    uint8_t pixels[W*H*4];
    for(UINT i=0;i<W*H;i++){pixels[i*4]=flags[i];pixels[i*4+1]=(uint8_t)(251-i*7);pixels[i*4+2]=(uint8_t)(13+i*11);pixels[i*4+3]=(uint8_t)(97+i*3);}
    HRESULT hr=S_OK;int passed=0,mapped_ok=0;
    ID3D11Texture2D *input=NULL,*output=NULL,*readback=NULL;
    ID3D11ShaderResourceView *view=NULL;ID3D11RenderTargetView *target=NULL;ID3D11SamplerState *sampler=NULL;
    D3D11_TEXTURE2D_DESC desc={.Width=W,.Height=H,.MipLevels=1,.ArraySize=1,.Format=DXGI_FORMAT_R8G8B8A8_UNORM,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE};
    D3D11_SUBRESOURCE_DATA initial={.pSysMem=pixels,.SysMemPitch=W*4};
    TRY(ID3D11Device_CreateTexture2D(device,&desc,&initial,&input));
    TRY(ID3D11Device_CreateShaderResourceView(device,(ID3D11Resource*)input,NULL,&view));
    desc.Format=DXGI_FORMAT_R32_UINT;desc.BindFlags=D3D11_BIND_RENDER_TARGET;
    TRY(ID3D11Device_CreateTexture2D(device,&desc,NULL,&output));
    TRY(ID3D11Device_CreateRenderTargetView(device,(ID3D11Resource*)output,NULL,&target));
    desc.BindFlags=0;desc.Usage=D3D11_USAGE_STAGING;desc.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    TRY(ID3D11Device_CreateTexture2D(device,&desc,NULL,&readback));
    D3D11_SAMPLER_DESC sampling={.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT,.AddressU=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressV=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressW=D3D11_TEXTURE_ADDRESS_CLAMP,.MaxLOD=D3D11_FLOAT32_MAX};
    TRY(ID3D11Device_CreateSamplerState(device,&sampling,&sampler));
    ID3D11DeviceContext_ClearState(context);
    ID3D11DeviceContext_IASetPrimitiveTopology(context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
    ID3D11DeviceContext_VSSetShader(context,vertex,NULL,0);
    ID3D11DeviceContext_PSSetShader(context,gather,NULL,0);
    ID3D11DeviceContext_PSSetShaderResources(context,8,1,&view);
    ID3D11DeviceContext_PSSetSamplers(context,0,1,&sampler);
    ID3D11DeviceContext_OMSetRenderTargets(context,1,&target,NULL);
    D3D11_VIEWPORT viewport={.Width=W,.Height=H,.MinDepth=0,.MaxDepth=1};
    ID3D11DeviceContext_RSSetViewports(context,1,&viewport);
    ID3D11DeviceContext_Draw(context,3,0);
    ID3D11DeviceContext_ClearState(context);
    ID3D11DeviceContext_CopyResource(context,(ID3D11Resource*)readback,(ID3D11Resource*)output);
    D3D11_MAPPED_SUBRESOURCE mapped;
    TRY(ID3D11DeviceContext_Map(context,(ID3D11Resource*)readback,0,D3D11_MAP_READ,0,&mapped));mapped_ok=1;
    for(UINT y=0;y<H;y++){UINT expected=0;const uint32_t *row=(const uint32_t*)((const uint8_t*)mapped.pData+y*mapped.RowPitch);
        for(UINT x=0;x<W;x++){expected+=(flags[y*W+x]&64)!=0;if(row[x]!=expected)goto done;}}
    passed=1;
done:
    if(mapped_ok)ID3D11DeviceContext_Unmap(context,(ID3D11Resource*)readback,0);
    ID3D11DeviceContext_ClearState(context);
    DROP(ID3D11SamplerState,sampler);DROP(ID3D11RenderTargetView,target);DROP(ID3D11ShaderResourceView,view);
    DROP(ID3D11Texture2D,readback);DROP(ID3D11Texture2D,output);DROP(ID3D11Texture2D,input);
    return passed;
}
#endif

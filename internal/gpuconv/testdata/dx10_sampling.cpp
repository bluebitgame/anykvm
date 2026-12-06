#include <windows.h>
#include <d3d11.h>
#include <d3dcompiler.h>
#include <algorithm>
#include <cmath>
#include <fstream>
#include <iostream>
#include <sstream>
#include <stdexcept>
#include <string>
#include <vector>
#include "progressive_sampling.h"
#include "progressive_dx10_sampling.h"

template<class T> struct Com {
    T *p=nullptr;
    ~Com(){if(p)p->Release();}
    T **out(){return &p;}
    T *operator->()const{return p;}
};
static void check(HRESULT hr,const char *operation) {
    if(FAILED(hr)){std::ostringstream message;message<<operation<<": 0x"<<std::hex<<hr;throw std::runtime_error(message.str());}
}
static void require(bool value,const char *message){if(!value)throw std::runtime_error(message);}
static void compile(const std::string &source,const char *entry,const char *profile,bool direct,Com<ID3DBlob> &code) {
    D3D_SHADER_MACRO macros[]={{"BK_DX10","1"},{"BK_DX10_SAMPLE_DIRECT",direct?"1":"0"},
        {"BK_DX10_COMPARE_DIRECT",direct?"1":"0"},{"BK_DX10_MRT8_TRANSPOSE","1"},
        {"BK_DX10_EXPORT_LINEAR","1"},{"BK_DX10_COMPACT_WIDE_ROWS","2"},
        {"BK_DX10_COMPACT_SINGLE_TRIANGLE","1"},{"BK_DX10_COMPACT_TILE_ROWS","16"},
        {"BK_DX10_COMPACT_NARROW_LIMIT","0"},{nullptr,nullptr}};
    Com<ID3DBlob> diagnostics;
    HRESULT hr=D3DCompile(source.data(),source.size(),"dx10-sampling",macros,nullptr,entry,profile,
        D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,code.out(),diagnostics.out());
    if(FAILED(hr)&&diagnostics.p)std::cerr.write((const char*)diagnostics->GetBufferPointer(),diagnostics->GetBufferSize());
    check(hr,"compile sampling shader");
}
static void testGatherFlags(ID3D11Device *device,ID3D11DeviceContext *context,
    ID3D11VertexShader *vertex,const std::string &source) {
    Com<ID3DBlob> code;compile(source,"reduceDirty","ps_4_1",true,code);
    Com<ID3D11PixelShader> shader;
    check(device->CreatePixelShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,shader.out()),"create Gather reduction");
    D3D11_SAMPLER_DESC sd={};sd.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT;
    sd.AddressU=sd.AddressV=sd.AddressW=D3D11_TEXTURE_ADDRESS_CLAMP;sd.MaxLOD=D3D11_FLOAT32_MAX;
    Com<ID3D11SamplerState> sampler;check(device->CreateSamplerState(&sd,sampler.out()),"create Gather sampler");
    for(unsigned columns:{16u,12u}) {
        unsigned rows=(256+columns-1)/columns,width=columns*2,height=rows*2;
        std::vector<unsigned char> pixels(width*height);
        for(unsigned i=0;i<columns*rows;i++)for(unsigned k=0;k<4;k++)
            pixels[((i/columns)*2+k/2)*width+(i%columns)*2+k%2]=(i>>(k*2))&3;
        D3D11_TEXTURE2D_DESC d={};d.Width=width;d.Height=height;d.MipLevels=d.ArraySize=1;
        d.Format=DXGI_FORMAT_R8_UNORM;d.SampleDesc.Count=1;d.Usage=D3D11_USAGE_IMMUTABLE;d.BindFlags=D3D11_BIND_SHADER_RESOURCE;
        D3D11_SUBRESOURCE_DATA data={pixels.data(),width,0};Com<ID3D11Texture2D> input,target,readback;
        Com<ID3D11ShaderResourceView> view;Com<ID3D11RenderTargetView> rtv;
        check(device->CreateTexture2D(&d,&data,input.out()),"create R8 Gather input");
        check(device->CreateShaderResourceView(input.p,nullptr,view.out()),"create R8 Gather SRV");
        d.Width=columns;d.Height=rows;d.Usage=D3D11_USAGE_DEFAULT;d.BindFlags=D3D11_BIND_RENDER_TARGET;
        check(device->CreateTexture2D(&d,nullptr,target.out()),"create R8 Gather output");
        check(device->CreateRenderTargetView(target.p,nullptr,rtv.out()),"create R8 Gather RTV");
        d.Usage=D3D11_USAGE_STAGING;d.BindFlags=0;d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
        check(device->CreateTexture2D(&d,nullptr,readback.out()),"create R8 Gather staging");
        context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        context->VSSetShader(vertex,nullptr,0);context->PSSetShader(shader.p,nullptr,0);
        context->PSSetShaderResources(0,1,&view.p);context->PSSetSamplers(0,1,&sampler.p);
        context->OMSetRenderTargets(1,&rtv.p,nullptr);D3D11_VIEWPORT viewport={0,0,float(columns),float(rows),0,1};
        context->RSSetViewports(1,&viewport);context->Draw(3,0);context->ClearState();context->CopyResource(readback.p,target.p);
        D3D11_MAPPED_SUBRESOURCE mapped;check(context->Map(readback.p,0,D3D11_MAP_READ,0,&mapped),"map R8 Gather flags");
        for(unsigned i=0;i<columns*rows;i++) {
            unsigned expected=0;for(unsigned k=0;k<4;k++)expected|=(i>>(k*2))&3;
            unsigned actual=((const unsigned char*)mapped.pData)[i/columns*mapped.RowPitch+i%columns];
            require(actual==expected,"R8 Gather dropped or mixed independent flags");
        }
        context->Unmap(readback.p,0);
    }
    std::cout<<"R8 Gather preserved all 256 flag combinations, including non-power-of-two dimensions\n";
}
int main(int argc,char **argv)try {
    require(argc==3,"sampling and full shader paths required");
    std::ifstream file(argv[1]);std::string source((std::istreambuf_iterator<char>(file)),{});
    Com<ID3D11Device> device;Com<ID3D11DeviceContext> context;
    D3D_FEATURE_LEVEL requested=D3D_FEATURE_LEVEL_10_1,selected;
    HRESULT available=D3D11CreateDevice(nullptr,D3D_DRIVER_TYPE_HARDWARE,nullptr,0,&requested,1,D3D11_SDK_VERSION,
        device.out(),&selected,context.out());
    if(FAILED(available)){std::cout<<"FL10.1 hardware unavailable: 0x"<<std::hex<<available<<"\n";return 77;}
    Com<ID3DBlob> vertexCode;compile(source,"fullscreen","vs_4_1",true,vertexCode);
    Com<ID3D11VertexShader> vertex;
    check(device->CreateVertexShader(vertexCode->GetBufferPointer(),vertexCode->GetBufferSize(),nullptr,vertex.out()),"create VS");
    Com<ID3D11PixelShader> shaders[2];
    for(unsigned sample=0;sample<2;sample++) {
        Com<ID3DBlob> code,assembly;compile(source,"testSample","ps_4_1",sample==0,code);
        check(D3DDisassemble(code->GetBufferPointer(),code->GetBufferSize(),0,nullptr,assembly.out()),"disassemble PS");
        std::string text((const char*)assembly->GetBufferPointer(),assembly->GetBufferSize());
        require((text.find("sample_l")!=std::string::npos)==(sample==1),"wrong texture opcode for sampling variant");
        require((text.find("CB1[")!=std::string::npos)==(sample==1),"direct variant retained the sampling matrix");
        require(text.find("if_nz")==std::string::npos&&text.find("if_z")==std::string::npos&&text.find("switch")==std::string::npos,
            "sampling shader contains a dynamic branch");
        check(device->CreatePixelShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,shaders[sample].out()),"create PS");
    }
    std::ifstream fullFile(argv[2]);std::string fullSource((std::istreambuf_iterator<char>(fullFile)),{});
    for(bool direct:{true,false})for(const char *entry:{"compareTile","compareRetained","reduceTile","compactMRT8","compactBGRA"}) {
        Com<ID3DBlob> code;Com<ID3D11PixelShader> shader;
        compile(fullSource,entry,"ps_4_1",direct,code);
        check(device->CreatePixelShader(code->GetBufferPointer(),code->GetBufferSize(),nullptr,shader.out()),"create production sampling PS");
    }
    std::cout<<"production comparison/BGRA/MRT8 Load and linear shaders created\n";
    testGatherFlags(device.p,context.p,vertex.p,fullSource);
    Com<ID3D11SamplerState> sampler;
    D3D11_SAMPLER_DESC sd={};sd.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT;
    sd.AddressU=sd.AddressV=sd.AddressW=D3D11_TEXTURE_ADDRESS_CLAMP;sd.MaxLOD=D3D11_FLOAT32_MAX;
    check(device->CreateSamplerState(&sd,sampler.out()),"create linear sampler");
    // Distinct horizontal, vertical and checkerboard channels expose phase errors.
    const unsigned char pixels[]={0,0,0,255,200,0,120,255,0,160,120,255,200,160,0,255};
    D3D11_TEXTURE2D_DESC input={};input.Width=input.Height=2;input.MipLevels=input.ArraySize=1;
    input.Format=DXGI_FORMAT_R8G8B8A8_UNORM;input.SampleDesc.Count=1;input.Usage=D3D11_USAGE_IMMUTABLE;input.BindFlags=D3D11_BIND_SHADER_RESOURCE;
    D3D11_SUBRESOURCE_DATA data={pixels,8,0};Com<ID3D11Texture2D> texture;Com<ID3D11ShaderResourceView> view;
    check(device->CreateTexture2D(&input,&data,texture.out()),"create source texture");
    check(device->CreateShaderResourceView(texture.p,nullptr,view.out()),"create source view");
    for(unsigned mode=0;mode<6;mode++) {
        bool direct=mode==0,unscaledRotation=mode==5;unsigned rotation=mode>=2&&mode<=4?(mode-1)*90:unscaledRotation?90:0;
        unsigned w=(direct||unscaledRotation)?2:6,h=(direct||unscaledRotation)?2:8;
        unsigned x0=(direct||unscaledRotation)?0:1,y0=(direct||unscaledRotation)?0:2,fw=(direct||unscaledRotation)?2:4,fh=fw;
        uint32_t settings[16]={1,6,w,h,0,0,0,0,2,2,rotation,0,x0,y0,fw,fh};
        unsigned sample=dx10_sampling_variant(settings);require(sample==unsigned(!direct),"wrong host variant selection");
        D3D11_BUFFER_DESC bd={};bd.ByteWidth=sizeof(settings);bd.Usage=D3D11_USAGE_IMMUTABLE;bd.BindFlags=D3D11_BIND_CONSTANT_BUFFER;
        D3D11_SUBRESOURCE_DATA constants={settings,0,0};Com<ID3D11Buffer> config,matrix;
        check(device->CreateBuffer(&bd,&constants,config.out()),"create geometry constants");
        if(!direct) {
            uint32_t geometry[12]={2,2,0,rotation,w,h,x0,y0,fw,fh};float rows[8];
            bk_progressive_sample_matrix(rows,geometry);bd.ByteWidth=sizeof(rows);constants.pSysMem=rows;
            check(device->CreateBuffer(&bd,&constants,matrix.out()),"create sampling matrix");
        }
        D3D11_TEXTURE2D_DESC output=input;output.Width=w;output.Height=h;output.Usage=D3D11_USAGE_DEFAULT;output.BindFlags=D3D11_BIND_RENDER_TARGET;
        Com<ID3D11Texture2D> target,readback;Com<ID3D11RenderTargetView> rtv;
        check(device->CreateTexture2D(&output,nullptr,target.out()),"create render target");
        check(device->CreateRenderTargetView(target.p,nullptr,rtv.out()),"create target view");
        output.Usage=D3D11_USAGE_STAGING;output.BindFlags=0;output.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
        check(device->CreateTexture2D(&output,nullptr,readback.out()),"create readback");
        context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        context->VSSetShader(vertex.p,nullptr,0);context->PSSetShader(shaders[sample].p,nullptr,0);
        context->PSSetConstantBuffers(0,1,&config.p);context->PSSetShaderResources(3,1,&view.p);
        if(!direct){context->PSSetConstantBuffers(1,1,&matrix.p);context->PSSetSamplers(0,1,&sampler.p);}
        context->OMSetRenderTargets(1,&rtv.p,nullptr);D3D11_VIEWPORT viewport={0,0,float(w),float(h),0,1};
        context->RSSetViewports(1,&viewport);context->Draw(3,0);context->ClearState();context->CopyResource(readback.p,target.p);
        D3D11_MAPPED_SUBRESOURCE mapped;check(context->Map(readback.p,0,D3D11_MAP_READ,0,&mapped),"map samples");
        for(unsigned y=0;y<h;y++)for(unsigned x=0;x<w;x++) {
            double expected[3]={0,0,0};
            if(x>=x0&&x<x0+fw&&y>=y0&&y<y0+fh) {
                double u=(double(x)-x0+0.5)/fw,v=(double(y)-y0+0.5)/fh,a=u,b=v;
                if(rotation==90){a=v;b=1-u;}else if(rotation==180){a=1-u;b=1-v;}else if(rotation==270){a=1-v;b=u;}
                a=std::clamp(a*2-0.5,0.0,1.0);b=std::clamp(b*2-0.5,0.0,1.0);
                expected[0]=200*a;expected[1]=160*b;expected[2]=120*(a+b-2*a*b);
            }
            const unsigned char *got=(const unsigned char*)mapped.pData+y*mapped.RowPitch+x*4;
            for(unsigned c=0;c<3;c++)if(std::abs(double(got[c])-std::round(expected[c]))>1) {
                std::ostringstream error;error<<"mode="<<mode<<" pixel="<<x<<","<<y<<" channel="<<c<<" got="<<unsigned(got[c])<<" expected="<<expected[c];
                throw std::runtime_error(error.str());
            }
        }
        context->Unmap(readback.p,0);std::cout<<"passed mode="<<mode<<" rotation="<<rotation<<"\n";
    }
    std::cout<<"FL10.1 Load/linear opcode, branch, matrix and pixel checks passed\n";return 0;
}catch(const std::exception &error){std::cerr<<error.what()<<"\n";return 1;}

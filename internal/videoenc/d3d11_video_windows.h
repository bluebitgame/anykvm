#ifndef BK_D3D11_VIDEO_WINDOWS_H
#define BK_D3D11_VIDEO_WINDOWS_H
// Included after the D3D11 interfaces and bk_vendor_options definition.
typedef struct {
    ID3D11VertexShader *full_vertex;
    ID3D11PixelShader *full_luma, *full_chroma;
    ID3D11ShaderResourceView *full_source;
    ID3D11RenderTargetView *full_y, *full_uv;
    ID3D11Buffer *full_geometry;
    ID3D11SamplerState *full_sampler;
    ID3D11RasterizerState *full_raster;
    ID3D11Texture2D *full_destination; // borrowed; plane views retain it
    HANDLE shared_handle;
    ID3D11Texture2D *shared_texture;
    IDXGIKeyedMutex *shared_mutex;
    ID3D11VideoDevice *video_device;
    ID3D11VideoContext *video_context;
    ID3D11VideoProcessorEnumerator *enumerator;
    ID3D11VideoProcessor *processor;
    ID3D11VideoProcessorInputView *input_view;
    ID3D11VideoProcessorOutputView *output_view;
    UINT input_width, input_height;
    ID3D11Texture2D *destination; // borrowed; output_view retains the resource
    UINT output_width, output_height;
    int rotation;
} bk_d3d_converter;
void bk_d3d_converter_close(bk_d3d_converter *);
void bk_d3d_full_close(bk_d3d_converter *);
HRESULT bk_d3d_full_range(bk_d3d_converter *, ID3D11Device *, ID3D11DeviceContext *, ID3D11Texture2D *,
                         const bk_vendor_options *, int);
// 0 means GPU conversion succeeded; 1 means no input was encoded and CPU
// fallback is safe. No staging resources or CPU mappings are used here.
int bk_d3d_convert(bk_d3d_converter *, ID3D11Device *, ID3D11DeviceContext *, ID3D11Texture2D *,
                   const bk_vendor_options *, uintptr_t, int, char *, size_t);
#endif

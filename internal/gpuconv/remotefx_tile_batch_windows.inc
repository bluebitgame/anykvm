/* CPU decode buffers are borrowed. Copy their visible samples into owned
 * signed-16 storage before returning; command boundaries submit pending draws. */
static int tile_resources(bk_rfx_gpu *p) {
    rfx_tile_batch *b=&p->tiles;HRESULT hr=S_OK;
    unsigned required=((b->count+RFX_ATLAS_COLUMNS-1)/RFX_ATLAS_COLUMNS)*64;
    if(required>b->height){
        unsigned height=64;while(height<required)height*=2;
        DROP(ID3D11ShaderResourceView,b->planes);DROP(ID3D11Texture2D,b->texture);b->height=0;
        D3D11_TEXTURE2D_DESC d={0};d.Width=RFX_ATLAS_WIDTH;d.Height=height;
        d.MipLevels=d.ArraySize=d.SampleDesc.Count=1;d.Format=DXGI_FORMAT_R16G16B16A16_SINT;
        d.BindFlags=D3D11_BIND_SHADER_RESOURCE;
        TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&b->texture));
        TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)b->texture,NULL,&b->planes));
        b->height=height;
    }
    if(!b->rect_buffer){
        D3D11_BUFFER_DESC d={0};d.ByteWidth=sizeof(b->rects);d.Usage=D3D11_USAGE_DYNAMIC;
        d.BindFlags=D3D11_BIND_SHADER_RESOURCE;d.CPUAccessFlags=D3D11_CPU_ACCESS_WRITE;
        TRY(ID3D11Device_CreateBuffer(p->device,&d,NULL,&b->rect_buffer));
    }
    if(!b->rect_view){
        D3D11_SHADER_RESOURCE_VIEW_DESC d={0};d.Format=DXGI_FORMAT_R32G32B32A32_SINT;
        d.ViewDimension=D3D11_SRV_DIMENSION_BUFFER;d.Buffer.NumElements=RFX_BATCH_TILES*2;
        TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)b->rect_buffer,&d,&b->rect_view));
    }
done:return FAILED(hr)?failure(p,hr,"16-bit tile batch resources"):0;
}

static int flush_tiles(bk_rfx_gpu *p) {
    rfx_tile_batch *b=&p->tiles;if(!b->count)return 0;
    rfx_surface *s=b->surface;if(!s||!s->valid)return failure(p,E_INVALIDARG,"tile batch surface");
    if(tile_resources(p))return -1;
    HRESULT hr;D3D11_MAPPED_SUBRESOURCE m;unbind(p);target_viewport(p,s->width,s->height);
    unsigned width=b->count<RFX_ATLAS_COLUMNS?b->count*64:RFX_ATLAS_WIDTH;
    unsigned height=((b->count+RFX_ATLAS_COLUMNS-1)/RFX_ATLAS_COLUMNS)*64;
    D3D11_BOX box={0,0,0,width,height,1};
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)b->texture,0,&box,b->pixels,RFX_ATLAS_WIDTH*8,0);
    hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)b->rect_buffer,0,D3D11_MAP_WRITE_DISCARD,0,&m);
    if(FAILED(hr))return failure(p,hr,"tile instance discard map");
    memcpy(m.pData,b->rects,b->count*sizeof(*b->rects));ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)b->rect_buffer,0);
    hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)p->geometry,0,D3D11_MAP_WRITE_DISCARD,0,&m);
    if(FAILED(hr))return failure(p,hr,"tile geometry discard map");
    memset(m.pData,0,64);float scale[]={0,2.0f/s->width,-2.0f/s->height,0};memcpy((char *)m.pData+48,scale,sizeof(scale));
    ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)p->geometry,0);
    ID3D11DeviceContext_VSSetShader(p->context,p->tile_vertex,NULL,0);
    ID3D11DeviceContext_VSSetShaderResources(p->context,4,1,&b->rect_view);
    ID3D11DeviceContext_PSSetShader(p->context,p->yuv,NULL,0);p->bound_pixel=p->yuv;
    ID3D11DeviceContext_PSSetShaderResources(p->context,0,1,&b->planes);
    ID3D11DeviceContext_OMSetRenderTargets(p->context,1,&s->target,s->drawing_frame?s->depth_view:NULL);
    ID3D11DeviceContext_OMSetDepthStencilState(p->context,s->drawing_frame?p->depth_update:NULL,0);
    p->bound_depth=s->drawing_frame?DRAW_UPDATE:0;
    ID3D11DeviceContext_OMSetBlendState(p->context,NULL,NULL,~0u);p->bound_blend=0;
    ID3D11DeviceContext_DrawInstanced(p->context,6,b->count,0,0);
    ID3D11ShaderResourceView *empty=NULL;ID3D11DeviceContext_VSSetShaderResources(p->context,4,1,&empty);
    ID3D11DeviceContext_VSSetShader(p->context,p->vertex,NULL,0);unbind(p);
    b->count=0;b->surface=NULL;
    hr=ID3D11Device_GetDeviceRemovedReason(p->device);
    return FAILED(hr)?failure(p,hr,"16-bit tile batch draw"):0;
}

static int tile_slot(bk_rfx_gpu *p,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b) {
    rfx_surface *s=p->current;
    if(!s||r>(unsigned)s->width||b>(unsigned)s->height||l<x||t<y||r-x>64||b-y>64||l>=r||t>=b)
        return failure(p,E_INVALIDARG,"tile rectangle");
    if((p->tiles.surface!=s||p->tiles.count==RFX_BATCH_TILES)&&flush_tiles(p))return -1;
    if(!p->tiles.pixels){
        p->tiles.pixels=calloc((size_t)RFX_ATLAS_WIDTH*RFX_ATLAS_HEIGHT*4,sizeof(int16_t));
        if(!p->tiles.pixels)return failure(p,E_OUTOFMEMORY,"owned 16-bit tile pixels");
    }
    return 0;
}
static void commit_tile(bk_rfx_gpu *p,unsigned l,unsigned t,unsigned r,unsigned b) {
    rfx_tile_batch *batch=&p->tiles;unsigned n=batch->count++;
    rfx_tile_rect *v=&batch->rects[n];v->bounds[0]=l;v->bounds[1]=t;v->bounds[2]=r;v->bounds[3]=b;
    v->offset[0]=(n%RFX_ATLAS_COLUMNS)*64-l;v->offset[1]=(n/RFX_ATLAS_COLUMNS)*64-t;
    v->offset[2]=v->offset[3]=0;batch->surface=p->current;
}

/* The two input types specialize at compile time. Only wide CPU input needs
 * a range check; no per-pixel format flag is added to the GPU shader. */
#define RFX_PACK_TILE(name,type,wide) \
static unsigned name(bk_rfx_gpu *p,const type *planes,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b){ \
    unsigned n=p->tiles.count,invalid=0; \
    for(unsigned row=t;row<b;row++){ \
        unsigned at=(row-y)*64+l-x;const type *src=planes+at; \
        int16_t *dst=p->tiles.pixels+(((n/RFX_ATLAS_COLUMNS)*64+row-t)*RFX_ATLAS_WIDTH+(n%RFX_ATLAS_COLUMNS)*64)*4; \
        for(unsigned col=0;col<r-l;col++){ \
            int yy=src[col],cb=src[4096+col],cr=src[8192+col]; \
            if(wide)invalid|=((uint32_t)yy+32768u>65535u)|((uint32_t)cb+32768u>65535u)|((uint32_t)cr+32768u>65535u); \
            dst[col*4]=(int16_t)yy;dst[col*4+1]=(int16_t)cb;dst[col*4+2]=(int16_t)cr;dst[col*4+3]=0; \
        } \
    }return invalid; \
}
RFX_PACK_TILE(pack_tile16,int16_t,0)
RFX_PACK_TILE(pack_tile32,int32_t,1)
#undef RFX_PACK_TILE

static int queue_tile16(bk_rfx_gpu *p,const int16_t *planes,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b) {
    if(!planes||tile_slot(p,x,y,l,t,r,b))return 0;
    pack_tile16(p,planes,x,y,l,t,r,b);commit_tile(p,l,t,r,b);return 1;
}
static uint8_t tile_byte(int64_t value){value>>=21;return value<0?0:value>255?255:(uint8_t)value;}
static int queue_tile32(bk_rfx_gpu *p,const int32_t *planes,unsigned x,unsigned y,unsigned l,unsigned t,unsigned r,unsigned b) {
    if(!planes||tile_slot(p,x,y,l,t,r,b))return 0;
    if(!pack_tile32(p,planes,x,y,l,t,r,b)){commit_tile(p,l,t,r,b);return 1;}
    /* Wide inverse-transform overshoots cannot be truncated safely. Reuse the
     * existing pixel route for this clip; no wide YCbCr texture is retained. */
    uint8_t pixels[64*64*4];unsigned width=r-l;
    for(unsigned row=t;row<b;row++)for(unsigned col=l;col<r;col++){
        unsigned at=(row-y)*64+col-x;int64_t yy=((int64_t)planes[at]+4096)*65536;
        int64_t cb=planes[4096+at],cr=planes[8192+at];uint8_t *v=pixels+((row-t)*width+col-l)*4;
        v[0]=tile_byte(yy+116130*cb);v[1]=tile_byte(yy-22554*cb-46802*cr);v[2]=tile_byte(yy+91881*cr);v[3]=255;
    }
    return bk_rfx_gpu_pixels(p,p->current->id,l,t,width,b-t,pixels,(size_t)width*(b-t)*4)==0;
}

// One source for JPEG/HLSL and Progressive/Metal classification. The native
// Metal compiler stringifies this body; Go/offline HLSL expansion unwraps it.
// Adapters supply reference syntax, shared arrays, atomics and barriers only.
BK_TILE_SOLID_SHADER(
struct TileSolidState { uint first[4]; uint different; };
void tileSolidBegin(TILE_SOLID_REF(TileSolidState,state),uint lane TILE_SOLID_ARGS) {
    state.different=0;
    for(uint b=0;b<4;b++)state.first[b]=0;
    if(lane<16)TILE_SOLID_CLEAR(lane);
}
void tileSolidSample(TILE_SOLID_REF(TileSolidState,state),uint y,uint pixel) {
    uint band=(y&63u)/16;
    if((y&15u)==0)state.first[band]=pixel&0xffffffu;
    else if(state.first[band]!=(pixel&0xffffffu))state.different|=1u<<band;
}
void tileSolidEnd(TileSolidState state,uint3 group,uint lane,uint width,uint height TILE_SOLID_ARGS) {
    uint x=group.x*64+lane;
    for(uint b=0;b<4;b++) {
        if(x>=width || group.y*64+b*16>=height)continue;
        uint index=b*4+lane/16;
        if((lane&15u)==0)TILE_SOLID_FIRST(index)=state.first[b];
        if((state.different&(1u<<b))!=0)TILE_SOLID_DIFFERENT(index);
    }
    TILE_SOLID_BARRIER();
    for(uint b=0;b<4;b++) {
        if(x>=width || group.y*64+b*16>=height)continue;
        uint index=b*4+lane/16;
        if(state.first[b]!=TILE_SOLID_FIRST(index))TILE_SOLID_DIFFERENT(index);
    }
    TILE_SOLID_BARRIER();
}
)

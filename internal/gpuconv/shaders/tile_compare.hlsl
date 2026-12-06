// Shared by Progressive/RemoteFX and JPEG. Adapters define the sampling,
// geometry, baseline storage and flag destination. Alpha never marks a tile.
#ifndef ANYKVM_COMPARE_GROUP
#define ANYKVM_COMPARE_GROUP(group) group
#endif
#ifndef ANYKVM_COMPARE_STATE
#define ANYKVM_COMPARE_STATE uint
#define ANYKVM_COMPARE_BEGIN(state,lane) state=0
#define ANYKVM_COMPARE_SAMPLE(state,x,y,pixel)
#define ANYKVM_COMPARE_END(state,group,lane,dirty)
#endif
#if BK_FRAME_FLOAT_PIXELS
#define BK_COMPARE_COLOR_TYPE float3
#define BK_COMPARE_COLOR_ZERO float3(0,0,0)
#define BK_COMPARE_DIFFERENT(a,b) any((a)!=(b))
#define BK_COMPARE_PACK_COLOR(value) packCompareColor(value)
#else
#define BK_COMPARE_COLOR_TYPE uint
#define BK_COMPARE_COLOR_ZERO 0u
#define BK_COMPARE_DIFFERENT(a,b) ((((a)^(b))&0xffffff)!=0)
#define BK_COMPARE_PACK_COLOR(value) (value)
#endif
#ifndef BK_COMPARE_THREADS
#define BK_COMPARE_THREADS 64
#endif
#ifndef BK_COMPARE_NON_GRAY
#define BK_COMPARE_NON_GRAY(pixel) false
#endif
#define BK_COMPARE_WIDTH compareWidth()
#define BK_COMPARE_HEIGHT compareHeight()
#define BK_COMPARE_FORCE compareForce()
#define BK_COMPARE_CLEAR(value) groupDirty=value
#define BK_COMPARE_OR(value) InterlockedOr(groupDirty,value)
// D3DCompiler rejects empty parameter lists in macro definitions.
#define BK_COMPARE_LOAD groupDirty
#define BK_COMPARE_BARRIER GroupMemoryBarrierWithGroupSync
#define BK_COMPARE_PIXEL(x,y) comparePixel(x,y)
#define BK_COMPARE_PREVIOUS(offset,i) comparePrevious(offset)
#define BK_COMPARE_STORE(offset,pixel) compareStore(offset,pixel)
#ifndef BK_COMPARE_SOLID
#define BK_COMPARE_SOLID 0
#endif
groupshared uint groupDirty;
groupshared BK_COMPARE_COLOR_TYPE groupColor;
[numthreads(64,1,1)]
void compareTile(uint3 dispatchGroup : SV_GroupID,uint lane : SV_GroupIndex) {
    uint3 group=ANYKVM_COMPARE_GROUP(dispatchGroup);
#ifdef ANYKVM_COMPARE_SKIP
    ANYKVM_COMPARE_SKIP(group,lane)
#endif
    // ANYKVM_COMPARE_BODY
    if (lane==0) compareFlag(group.y*((width+63)/64)+group.x,comparison);
}

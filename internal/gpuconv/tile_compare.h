// One pixel loop and reduction for JPEG, RemoteFX, HLSL and Metal. Adapters
// provide sampling/baseline access, equality primitives and work publication.
// Bit 0 means changed; optional bit 1 means the 64x64 tile is not solid.
BK_TILE_COMPARE_SHADER(
    uint width=BK_COMPARE_WIDTH,height=BK_COMPARE_HEIGHT,force=BK_COMPARE_FORCE;
    if(lane==0) {
        BK_COMPARE_CLEAR(force);
        if(BK_COMPARE_SOLID)groupColor=BK_COMPARE_PIXEL(group.x*64,group.y*64);
    }
    ANYKVM_COMPARE_STATE state;
    ANYKVM_COMPARE_BEGIN(state,lane);
    BK_COMPARE_BARRIER();
    uint changed=0;
    BK_COMPARE_COLOR_TYPE color=BK_COMPARE_SOLID?groupColor:BK_COMPARE_COLOR_ZERO;
    for(uint i=lane;i<4096;i+=BK_COMPARE_THREADS) {
        uint x=group.x*64+i%64,y=group.y*64+i/64;
        if(x>=width||y>=height)continue;
        BK_COMPARE_COLOR_TYPE pixel=BK_COMPARE_SOLID&&i==0?color:BK_COMPARE_PIXEL(x,y);
        uint offset=(y*width+x)*4;
        // Once this lane found a difference, additional previous-pixel reads
        // cannot change its dirty vote. Keep visiting current pixels for stores
        // and codec preparation. In-place baselines are read before storing.
        if(force==0&&(changed&1)==0&&BK_COMPARE_DIFFERENT(pixel,BK_COMPARE_PREVIOUS(offset,i)))changed|=1;
        if(BK_COMPARE_SOLID&&BK_COMPARE_DIFFERENT(pixel,color))changed|=2;
        if(BK_COMPARE_NON_GRAY(pixel))changed|=4;
        BK_COMPARE_STORE(offset,pixel);
        ANYKVM_COMPARE_SAMPLE(state,x,y,pixel);
    }
    if(changed!=0)BK_COMPARE_OR(changed);
    BK_COMPARE_BARRIER();
    uint comparison=BK_COMPARE_LOAD;
    ANYKVM_COMPARE_END(state,group,lane,comparison);
)

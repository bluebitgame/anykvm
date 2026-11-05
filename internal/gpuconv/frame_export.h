// Export only admitted FIRST tiles. Other actions carry metadata only.
// Metadata and output are immutable job-owned buffers until completion.
BK_FRAME_EXPORT_SHADER(
    uint count=BK_EXPORT_META(0),phase=BK_EXPORT_META(4),slots=max(48u,count*6);
    if(group.x==0 && lane==0) {
        BK_EXPORT_INFO(slots,phase==2?0:count*BK_EXPORT_BYTES);
        BK_EXPORT_INFO(slots+1,0);
    }
    if(phase==2 || group.x>=count)return;
    uint tile=BK_EXPORT_META(8+group.x),w=BK_EXPORT_WIDTH,h=BK_EXPORT_HEIGHT,columns=(w+63)/64;
    uint tx=(tile%columns)*64,ty=(tile/columns)*64;
    if(lane==0)BK_EXPORT_INFO(group.x*6,BK_EXPORT_BYTES);
    for(uint i=lane;i<BK_EXPORT_BYTES/4;i+=64) {
        BK_EXPORT_PIXEL(group.x*(BK_EXPORT_BYTES/4)+i,exportValue(i,tx,ty,w,h));
    }
)

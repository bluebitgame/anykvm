// Exact BGRA -> RDP CLL=1 YCoCg420. Keep the integer rounding and 2x2
// chroma averaging used by pixelconv; comparison retains original BGRA.
BK_PLANAR_SHADER(COLOR,
int3 planarRGB(uint pixel) {
    return int3(int(pixel&255u),int((pixel>>8)&255u),int((pixel>>16)&255u));
}
uint planarY(int3 bgr) {return uint((bgr.x+2*bgr.y+bgr.z)>>2);}
)

// Each lane handles 8x2 pixels at a time. Every pixel is converted once;
// whole-word stores give each lane exclusive Y/Co/Cg output addresses.
BK_PLANAR_SHADER(EXPORT,
    uint count=BK_EXPORT_META(0),phase=BK_EXPORT_META(4),slots=max(48u,count*6);
    if(group.x==0 && lane==0) {
        BK_EXPORT_INFO(slots,phase==2?0:count*6144u);
        BK_EXPORT_INFO(slots+1,0);
    }
    if(phase==2 || group.x>=count)return;
    uint tile=BK_EXPORT_META(8+group.x),w=BK_EXPORT_WIDTH,h=BK_EXPORT_HEIGHT,columns=(w+63)/64;
    uint tx=(tile%columns)*64,ty=(tile/columns)*64,base=group.x*1536;
    if(lane==0)BK_EXPORT_INFO(group.x*6,6144u);
    for(uint block=lane;block<256;block+=64) {
        uint x=(block%8)*8,y=(block/8)*2,co=0,cg=0,top=0,bottom=0;
        for(uint j=0;j<4;j++) {
            uint x0=min(w-1,tx+x+j*2),x1=min(w-1,tx+x+j*2+1);
            uint y0=min(h-1,ty+y),y1=min(h-1,ty+y+1);
            int3 a=planarRGB(BK_EXPORT_READ(y0*w+x0)),b=planarRGB(BK_EXPORT_READ(y0*w+x1));
            int3 c=planarRGB(BK_EXPORT_READ(y1*w+x0)),d=planarRGB(BK_EXPORT_READ(y1*w+x1));
            int3 sum=a+b+c+d;
            co|=(uint((sum.x-sum.z)>>3)&255u)<<(j*8);
            cg|=(uint((2*sum.y-sum.x-sum.z)>>4)&255u)<<(j*8);
            top|=(planarY(a)|(planarY(b)<<8))<<((j&1)*16);
            bottom|=(planarY(c)|(planarY(d)<<8))<<((j&1)*16);
            if(j&1) {
                BK_EXPORT_PIXEL(base+(y*64+x+j*2-2)/4,top);
                BK_EXPORT_PIXEL(base+((y+1)*64+x+j*2-2)/4,bottom);
                top=0;bottom=0;
            }
        }
        BK_EXPORT_PIXEL(base+1024+(y/2*32+x/2)/4,co);
        BK_EXPORT_PIXEL(base+1280+(y/2*32+x/2)/4,cg);
    }
)

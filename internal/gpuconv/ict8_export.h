// The raster and compute exports use the same signed step-32 ICT8 lattice.
// Column-major samples feed the CPU's fused expansion/vertical DWT directly.
BK_ICT8_SHADER(COLOR,
uint3 ict8Color(uint pixel) {
    int b=int(pixel&255u),g=int((pixel>>8)&255u),r=int((pixel>>16)&255u);
    int3 ict=int3(9798*r+19235*g+3735*b,-5535*r-10868*g+16403*b,16377*r-13714*g-2663*b)>>10;
    ict.x-=4096;
    return uint3(clamp((ict+4112)>>5,int3(0,0,0),int3(255,255,255)));
}
)
BK_ICT8_SHADER(EXPORT,
    uint count=BK_EXPORT_META(0),phase=BK_EXPORT_META(4),slots=max(48u,count*6);
    if(group.x==0&&lane==0){BK_EXPORT_INFO(slots,phase==2?0:count*12288u);BK_EXPORT_INFO(slots+1,0);}
    if(phase==2||group.x>=count)return;
    uint tile=BK_EXPORT_META(8+group.x),w=BK_EXPORT_WIDTH,h=BK_EXPORT_HEIGHT,columns=(w+63)/64;
    uint tx=tile%columns*64,ty=tile/columns*64,base=group.x*3072;
    if(lane==0)BK_EXPORT_INFO(group.x*6,12288u);
    for(uint word=lane;word<1024;word+=64) {
        uint3 packed=uint3(0,0,0);
        for(uint j=0;j<4;j++) {
            uint index=word*4+j,x=min(w-1,tx+index/64),y=min(h-1,ty+index%64);
            packed|=ict8Color(BK_EXPORT_READ(y*w+x))<<(j*8);
        }
        BK_EXPORT_PIXEL(base+word,packed.x);
        BK_EXPORT_PIXEL(base+1024+word,packed.y);
        BK_EXPORT_PIXEL(base+2048+word,packed.z);
    }
)

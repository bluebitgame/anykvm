// Geometry and sampling shared by JPEG and RemoteFX on every shader backend.
// Resource reads, geometry fields and reference syntax come from the adapter.
BK_PIXEL_SAMPLER_SHADER(
void sampleRotation(uint x,uint y,BK_SAMPLE_OUT(sx),BK_SAMPLE_OUT(sy)) {
    sx=x;sy=y;
    if(BK_SAMPLE_ROTATION==90){sx=y;sy=BK_SAMPLE_HEIGHT-1-x;}
    else if(BK_SAMPLE_ROTATION==180){sx=BK_SAMPLE_WIDTH-1-x;sy=BK_SAMPLE_HEIGHT-1-y;}
    else if(BK_SAMPLE_ROTATION==270){sx=BK_SAMPLE_WIDTH-1-y;sy=x;}
}
void sampleNearest(uint x,uint y,BK_SAMPLE_OUT(sx),BK_SAMPLE_OUT(sy)) {
    x=min(x,BK_SAMPLE_OUTPUT_WIDTH-1);y=min(y,BK_SAMPLE_OUTPUT_HEIGHT-1);
    bool swap=BK_SAMPLE_ROTATION==90||BK_SAMPLE_ROTATION==270;
    uint w=swap?BK_SAMPLE_HEIGHT:BK_SAMPLE_WIDTH,h=swap?BK_SAMPLE_WIDTH:BK_SAMPLE_HEIGHT;
    // Preserve JPEG's pixel-center nearest-neighbor rounding.
    x=min(uint((float(x)+0.5)*float(w)/float(BK_SAMPLE_OUTPUT_WIDTH)),w-1);
    y=min(uint((float(y)+0.5)*float(h)/float(BK_SAMPLE_OUTPUT_HEIGHT)),h-1);
    sampleRotation(x,y,sx,sy);sx+=BK_SAMPLE_CROP_X;sy+=BK_SAMPLE_CROP_Y;
}
uint sourcePixel(uint x,uint y) {
    uint sx,sy;sampleRotation(x,y,sx,sy);
    return BK_SAMPLE_READ(sx+BK_SAMPLE_CROP_X,sy+BK_SAMPLE_CROP_Y);
}
void sampleAxis(uint x,uint source,uint target,BK_SAMPLE_OUT(lo),BK_SAMPLE_OUT(hi),BK_SAMPLE_OUT(weight)) {
    int numerator=int((2*x+1)*source)-int(target),denominator=int(2*target);
    numerator=clamp(numerator,0,int(source-1)*denominator);
    lo=uint(numerator)/uint(denominator);hi=min(lo+1,source-1);
    weight=(uint(numerator)%uint(denominator)*256+uint(denominator)/2)/uint(denominator);
}
uint fittedPixel(uint x,uint y) {
    if(x<BK_SAMPLE_FIT_X||y<BK_SAMPLE_FIT_Y||x>=BK_SAMPLE_FIT_X+BK_SAMPLE_FIT_WIDTH||y>=BK_SAMPLE_FIT_Y+BK_SAMPLE_FIT_HEIGHT)return 0xff000000;
    uint w=BK_SAMPLE_WIDTH,h=BK_SAMPLE_HEIGHT;
    if(BK_SAMPLE_ROTATION==90||BK_SAMPLE_ROTATION==270){w=BK_SAMPLE_HEIGHT;h=BK_SAMPLE_WIDTH;}
    x-=BK_SAMPLE_FIT_X;y-=BK_SAMPLE_FIT_Y;
    if(w==BK_SAMPLE_FIT_WIDTH&&h==BK_SAMPLE_FIT_HEIGHT)return sourcePixel(x,y)|0xff000000;
    uint x0,x1,wx,y0,y1,wy;
    sampleAxis(x,w,BK_SAMPLE_FIT_WIDTH,x0,x1,wx);sampleAxis(y,h,BK_SAMPLE_FIT_HEIGHT,y0,y1,wy);
    uint a=sourcePixel(x0,y0),b=sourcePixel(x1,y0),c=sourcePixel(x0,y1),d=sourcePixel(x1,y1),pixel=0xff000000;
    for(uint channel=0;channel<3;channel++) {
        uint shift=channel*8;
        uint top=((a>>shift)&255)*(256-wx)+((b>>shift)&255)*wx;
        uint bottom=((c>>shift)&255)*(256-wx)+((d>>shift)&255)*wx;
        pixel|=((top*(256-wy)+bottom*wy+32768)>>16)<<shift;
    }
    return pixel;
}
)

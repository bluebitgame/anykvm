// Scalar row/column reference, independent of the shader's interleaved workspace.
// All quantized coefficients are checked before the entropy kernels run.
static void referencePair(const float *v,uint size,uint i,bool reduced,float &low,float &high) {
 uint hi=reduced&&size==64?31:size/2;
 if(reduced&&size==64&&i==32){low=2*v[63]-v[62];high=0;return;}
 if(reduced&&i==hi){low=size==64?std::fma(-0.125f,v[60],std::fma(0.25f,v[61],0.875f*v[62])):std::fma(-0.25f,v[2*i-2],std::fma(0.5f,v[2*i-1],0.75f*v[2*i]));high=0;return;}
 float e=v[2*i],o=v[2*i+1],le=v[i?2*i-2:2],lo=v[i?2*i-1:1],r=v[!reduced&&i==size/2-1?2*i:2*i+2];
 high=0.5f*std::fma(-0.5f,e+r,o);low=std::fma(-0.125f,le+r,std::fma(0.25f,lo+o,0.75f*e));
}
static void checkFloatReference(uint inputMode,uint tile,uint component) {
 float current[4096],verticalLow[4096],verticalHigh[4096],column[64];int expected[4096];
 for(uint i=0;i<4096;i++)current[i]=inputValue(inputMode,tile,component,i);
 bool reduced=BK_PROGRESSIVE_REDUCE&&BK_STAGE_PASS==1;uint offset=0;
 float scale=std::exp2(6.0f-float(parameter(2)));
 for(uint level=0,size=64;level<3;level++) {
  uint hi=reduced&&size==64?31:size/2,lo=reduced?(size==64?33:(size+1)/2):size/2;
  uint hl=hi*lo,lh=lo*hi,hh=hi*hi;
  for(uint x=0;x<size;x++) {
   for(uint y=0;y<size;y++)column[y]=current[y*size+x];
   for(uint y=0;y<lo;y++){
    referencePair(column,size,y,reduced,verticalLow[y*size+x],verticalHigh[y*size+x]);
    if(size==64){verticalLow[y*size+x]=float((_Float16)verticalLow[y*size+x]);verticalHigh[y*size+x]=float((_Float16)verticalHigh[y*size+x]);}
   }
  }
  for(uint y=0;y<lo;y++)for(uint x=0;x<lo;x++) {
   float ll,h,v,d;referencePair(verticalLow+y*size,size,x,reduced,ll,h);referencePair(verticalHigh+y*size,size,x,reduced,v,d);
   current[y*lo+x]=ll;
   if(x<hi)expected[offset+y*hi+x]=int(std::nearbyint(h*scale));
   if(y<hi){expected[offset+hl+y*lo+x]=int(std::nearbyint(v*scale));if(x<hi)expected[offset+hl+lh+y*hi+x]=int(std::nearbyint(d*scale));}
  }
  offset+=hl+lh+hh;size=lo;
 }
 for(uint i=0;i<(reduced?81u:64u);i++)expected[offset+i]=int(std::nearbyint(current[i]*scale));
 uint base=(BK_STAGE_PASS==0?tile:parameter(8+tile))*12288+component*4096;
 for(uint i=0;i<4096;i++)if(std::abs(coefficient(base+i))>5832||std::abs(coefficient(base+i)-expected[i])>1)throw std::runtime_error("Float HLSL coefficient differs from scalar reference");
}

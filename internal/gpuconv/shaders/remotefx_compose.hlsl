// FL10 rasterization: CPU inverse-DWT planes are signed fixed-point Y/Cb/Cr.
Texture2D<int4> planes : register(t0);
Buffer<int4> tileRects : register(t4);
Texture2D<float4> pointerImage : register(t1);
Texture2D<uint> pointerMask : register(t2);
Texture2D<float4> cleanDesktop : register(t3);
cbuffer Geometry : register(b0) { int4 pointerRect; int4 mappedRect; float4 drawRect; float4 drawDepth; };

float4 vertex(uint id:SV_VertexID):SV_Position {
    const uint corners[6]={0,1,2,2,1,3};
    uint corner=corners[id];
    return float4(lerp(drawRect.xy,drawRect.zw,float2(corner&1,corner>>1)),drawDepth.x,1);
}

struct TilePixel {
    float4 position : SV_Position;
    nointerpolation int2 offset : TEXCOORD0;
};
TilePixel tileVertex(uint id:SV_VertexID,uint instance:SV_InstanceID) {
    const uint corners[6]={0,1,2,2,1,3};uint corner=corners[id];
    int4 bounds=tileRects.Load(instance*2);
    float2 pixel=lerp(float2(bounds.xy),float2(bounds.zw),float2(corner&1,corner>>1));
    TilePixel result;result.position=float4(pixel*drawDepth.yz+float2(-1,1),0,1);
    result.offset=tileRects.Load(instance*2+1).xy;return result;
}

// Exact signed 64-bit products/sums using SM4 integer operations. Overshooting
// int16 wavelets must match the CPU decoder instead of overflowing int32.
uint2 product(int value,int coefficient) {
    uint a=asuint(value),b=asuint(coefficient);
    uint low=(a&65535)*(b&65535);
    uint t=(a>>16)*(b&65535)+(low>>16);
    uint middle=(t&65535)+(a&65535)*(b>>16);
    uint high=(a>>16)*(b>>16)+(t>>16)+(middle>>16);
    high-=value<0?b:0;
    high-=coefficient<0?a:0;
    return uint2((middle<<16)|(low&65535),high);
}
uint2 addWide(uint2 a,uint2 b) {
    uint sum=a.x+b.x;
    return uint2(sum,a.y+b.y+uint(sum<a.x));
}
int byteValue(uint2 n) { return clamp(asint((n.x>>21)|(n.y<<11)),0,255); }
float4 yuv(TilePixel input):SV_Target {
    int2 p=int2(input.position.xy)+input.offset;
    int3 value=planes.Load(int3(p,0)).xyz;
    int yy=value.x,cb=value.y,cr=value.z;
    uint2 y=addWide(product(yy,65536),product(4096,65536));
    int r=byteValue(addWide(y,product(cr,91881)));
    int g=byteValue(addWide(addWide(y,product(cb,-22554)),product(cr,-46802)));
    int b=byteValue(addWide(y,product(cb,116130)));
    return float4(r,g,b,255)/255.0;
}
float4 cursorAlpha(float4 position:SV_Position):SV_Target {
    float4 value=pointerImage.Load(int3(int2(position.xy)-pointerRect.xy,0));
    value.rgb*=value.a;
    return value;
}
float4 cursorPremult(float4 position:SV_Position):SV_Target {
    return pointerImage.Load(int3(int2(position.xy)-pointerRect.xy,0));
}
float4 cursorROP(float4 position:SV_Position):SV_Target {
    int2 p=int2(position.xy),source=p-pointerRect.xy;
    uint3 xorColor=uint3(pointerImage.Load(int3(source,0)).rgb*255.0+0.5);
    uint mask=pointerMask.Load(int3(source,0));
    int2 background=p-mappedRect.xy;
    uint3 color=0;
    if(all(background>=0)&&all(background<mappedRect.zw))
        color=uint3(cleanDesktop.Load(int3(background,0)).rgb*255.0+0.5);
    return float4((color&mask)^xorColor,255)/255.0;
}
float4 copyPixels(float4 position:SV_Position):SV_Target {
    int2 source=int2(position.xy)-mappedRect.xy+pointerRect.xy;
    return cleanDesktop.Load(int3(source,0));
}
float4 solidPixels(float4 position:SV_Position):SV_Target {
    uint color=asuint(pointerRect.x);
    return float4((color>>16)&255,(color>>8)&255,color&255,255)/255.0;
}

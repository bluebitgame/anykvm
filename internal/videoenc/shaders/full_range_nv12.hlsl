// RDP AVC420 uses full-range BT.709. Separate FL10 pixel shaders write the
// native NV12 planes directly; the driver Video Processor ignores full range
// on the legacy Intel host. No limited-range intermediate is relabeled.
Texture2D<float4> desktop : register(t0);
SamplerState linearClamp : register(s0);
cbuffer Geometry : register(b0) {
    float4 destination;
    float4 sourceU;
    float4 sourceV;
};

float4 vertex(uint id : SV_VertexID) : SV_Position {
    float2 p = float2((id << 1) & 2, id & 2);
    return float4(p * float2(2, -2) + float2(-1, 1), 0, 1);
}

float3 rgbAt(float2 pixel) {
    if (any(pixel < destination.xy) || any(pixel >= destination.zw)) return 0;
    float2 p = (pixel - destination.xy) / (destination.zw - destination.xy);
    float2 uv = float2(dot(float3(p, 1), sourceU.xyz), dot(float3(p, 1), sourceV.xyz));
    return desktop.SampleLevel(linearClamp, uv, 0).rgb;
}

float luma(float4 pixel : SV_Position) : SV_Target {
    return dot(rgbAt(pixel.xy), float3(0.2126, 0.7152, 0.0722));
}

float2 chroma(float4 pixel : SV_Position) : SV_Target {
    float2 p = floor(pixel.xy) * 2 + 0.5;
    float3 rgb = (rgbAt(p) + rgbAt(p + float2(1, 0)) +
                  rgbAt(p + float2(0, 1)) + rgbAt(p + 1)) * 0.25;
    return saturate(float2(dot(rgb, float3(-0.114572, -0.385428, 0.5)),
                           dot(rgb, float3(0.5, -0.454153, -0.045847))) + 128.0 / 255.0);
}

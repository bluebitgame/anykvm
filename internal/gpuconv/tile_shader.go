package gpuconv

import (
	_ "embed"
	"strings"
)

//go:embed shaders/progressive.hlsl
var ProgressiveShaderSource string

//go:embed shaders/progressive_dx10.hlsl
var progressiveDX10Shader string

// ProgressiveD3DSource isolates DX10 preprocessing from the unchanged SM5 codec.
func ProgressiveD3DSource(source string) string {
	source = strings.ReplaceAll(source, "\r\n", "\n")
	start := strings.Index(source, "#if !BK_PROGRESSIVE_REDUCE\nuint upgradeCount")
	end := strings.Index(source, "// Each lane owns an independent component stream.")
	if start < 0 || end <= start {
		return source
	}
	return "#ifdef BK_DX10\n" + progressiveDX10Shader + "\n#else\n" + source + "\n#endif\n"
}

//go:embed shaders/tile_compare.hlsl
var tileCompareShader string

//go:embed tile_compare.h
var tileCompareBody string

//go:embed pixel_sampler.h
var pixelSamplerBody string

//go:embed frame_analyzer_shader.h
var frameAnalyzerShader string

//go:embed frame_export.h
var frameExportShader string

//go:embed planar_export.h
var planarExportShader string

//go:embed ict8_export.h
var ict8ExportShader string

//go:embed shaders/frame_surface.hlsl
var FrameSurfaceSource string

//go:embed shaders/tile_solid.h
var tileSolidShader string

// WithTileSolid uses the same 16x16 color classifier as the native Metal path.
// Only its address spaces, atomics and barriers are supplied by the adapter.
func WithTileSolid(source string) string {
	_, body, _ := strings.Cut(tileSolidShader, "BK_TILE_SOLID_SHADER(")
	body = strings.TrimSuffix(strings.TrimSpace(body), ")")
	return strings.ReplaceAll(source, "// ANYKVM_TILE_SOLID", body)
}

// WithTileCompare expands the shared kernel before runtime D3D compilation.
// tools/build_shaders.py performs the same expansion for Vulkan and provenance.
func WithTileCompare(source, entry string) string {
	source = strings.ReplaceAll(source, "// ANYKVM_FRAME_SURFACE", FrameSurfaceSource)
	for _, section := range strings.Split(ict8ExportShader, "BK_ICT8_SHADER(")[1:] {
		name, body, _ := strings.Cut(section, ",\n")
		body, _, _ = strings.Cut(body, "\n)")
		source = strings.ReplaceAll(source, "// ANYKVM_ICT8_"+name, body)
	}
	for _, section := range strings.Split(planarExportShader, "BK_PLANAR_SHADER(")[1:] {
		name, body, _ := strings.Cut(section, ",\n")
		body, _, _ = strings.Cut(body, "\n)")
		source = strings.ReplaceAll(source, "// ANYKVM_PLANAR_"+name, body)
	}
	_, export, _ := strings.Cut(frameExportShader, "BK_FRAME_EXPORT_SHADER(")
	export = strings.TrimSuffix(strings.TrimSpace(export), ")")
	source = strings.ReplaceAll(source, "// ANYKVM_FRAME_EXPORT", export)
	for _, section := range strings.Split(frameAnalyzerShader, "BK_FRAME_SHADER(")[1:] {
		name, body, _ := strings.Cut(section, ",\n")
		body, _, _ = strings.Cut(body, "\n)")
		source = strings.ReplaceAll(source, "// ANYKVM_FRAME_"+name, body)
	}
	kernel := strings.Replace(tileCompareShader, "void compareTile(", "void "+entry+"(", 1)
	source = strings.ReplaceAll(source, "// ANYKVM_TILE_COMPARE", kernel)
	_, body, _ := strings.Cut(tileCompareBody, "BK_TILE_COMPARE_SHADER(")
	body = strings.TrimSuffix(strings.TrimSpace(body), ")")
	source = strings.ReplaceAll(source, "// ANYKVM_COMPARE_BODY", body)
	source = strings.ReplaceAll(source, "ANYKVM_COMPARE_BODY", body)
	_, sampler, _ := strings.Cut(pixelSamplerBody, "BK_PIXEL_SAMPLER_SHADER(")
	sampler = strings.TrimSuffix(strings.TrimSpace(sampler), ")")
	return WithTileSolid(strings.ReplaceAll(source, "// ANYKVM_PIXEL_SAMPLER", sampler))
}

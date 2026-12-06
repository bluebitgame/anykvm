package gpuconv

// TileAction is shared by CPU/GPU analysis and all image codecs. Values are an
// internal dispatch ABI, not RDP/VNC wire command IDs. First100 is terminal for
// codecs without progressive stages, including JPEG, Planar and ClearCodec.
type TileAction uint8

const (
	TileNone TileAction = iota
	TileSolidFill
	TileSurfaceCopy
	TileFirst
	TileUpgrade
)

// Encoding-oriented aliases keep generic consumers independent of codec names.
const (
	TileCopy   = TileSurfaceCopy
	TileEncode = TileFirst
	TileRefine = TileUpgrade
)

// TileQuality describes completion of an encoder's coefficient/precision stages,
// not RGB fidelity or a JPEG quality parameter. 25 starts the MaxCompression quality ladder.
type TileQuality uint8

const (
	TileQuality25  TileQuality = 25
	TileQuality50  TileQuality = 50
	TileQuality75  TileQuality = 75
	TileQuality100 TileQuality = 100
)

type TileDecision struct {
	Action  TileAction
	Quality TileQuality
}

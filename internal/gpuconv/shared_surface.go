package gpuconv

// SharedSurfaceImporter pins an imported Windows texture without reading pixels.
// A returned release function owns its own resource reference, so it stays
// valid after importer Close or a change of capture adapter.
type SharedSurfaceImporter interface {
	Pin(*Surface) (func(), error)
	Close()
}

func NewSharedSurfaceImporter() (SharedSurfaceImporter, error) { return newSharedSurfaceImporter() }

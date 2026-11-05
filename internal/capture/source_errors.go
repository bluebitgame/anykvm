package capture

import "errors"

// ErrSourceConnection identifies an upstream connection or authentication
// failure before graphics negotiation. Changing output codecs cannot fix it.
var ErrSourceConnection = errors.New("source connection failed")

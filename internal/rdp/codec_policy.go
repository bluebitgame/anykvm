package rdp

import (
	"encoding/json"
	"errors"
	"gopkg.in/yaml.v3"
	"strings"
)

// CodecOptions is the set of encodings a server permits during negotiation.
type CodecOptions struct {
	AVC         bool `yaml:"avc"`
	Progressive bool `yaml:"progressive"`
	Planar      bool `yaml:"planar"`
	ClearCodec  bool `yaml:"clearcodec"`
	HEVC444     bool `yaml:"hevc444"` // Native HEVC 4:4:4, default off.
	HEVC        bool `yaml:"hevc"`    // Main 8-bit 4:2:0; default off.
}

func DefaultCodecOptions() CodecOptions {
	return CodecOptions{AVC: true, Progressive: true, Planar: true, ClearCodec: true}
}

func (o CodecOptions) Validate() error {
	if !o.HEVC444 && !o.HEVC && !o.AVC && !o.Progressive && !o.Planar && !o.ClearCodec {
		return errors.New("rdp.codecs must allow at least one implemented encoding")
	}
	return nil
}

func (o CodecOptions) String() string {
	var names []string
	for _, entry := range []struct {
		name    string
		enabled bool
	}{{"hevc444", o.HEVC444}, {"hevc", o.HEVC}, {"avc", o.AVC}, {"progressive", o.Progressive}, {"planar", o.Planar}, {"clearcodec", o.ClearCodec}} {
		if entry.enabled {
			names = append(names, entry.name)
		}
	}
	return strings.Join(names, ",")
}

// AVC is canonical; the old H264/h264 key remains readable. If both are
// supplied, AVC takes precedence, including an explicit false value.
func (o *CodecOptions) UnmarshalYAML(node *yaml.Node) error {
	type plain CodecOptions
	next := plain(*o)
	if err := node.Decode(&next); err != nil {
		return err
	}
	var legacy *yaml.Node
	canonical := false
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "avc":
			canonical = true
		case "h264":
			legacy = node.Content[i+1]
		}
	}
	if !canonical && legacy != nil {
		if err := legacy.Decode(&next.AVC); err != nil {
			return err
		}
	}
	*o = CodecOptions(next)
	return nil
}

func (o *CodecOptions) UnmarshalJSON(data []byte) error {
	type plain CodecOptions
	next := plain(*o)
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var legacy json.RawMessage
	canonical := false
	for key, value := range fields {
		switch strings.ToLower(key) {
		case "avc":
			canonical = true
		case "h264":
			legacy = value
		}
	}
	if !canonical && legacy != nil {
		if err := json.Unmarshal(legacy, &next.AVC); err != nil {
			return err
		}
	}
	*o = CodecOptions(next)
	return nil
}

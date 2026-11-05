package rdp

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAVCConfigAliases(t *testing.T) {
	for _, tc := range []struct {
		yaml, json string
		want       bool
	}{
		{"h264: false", `{"H264":false}`, false},
		{"h264: true", `{"h264":true}`, true},
		{"avc: false", `{"AVC":false}`, false},
		{"avc: true", `{"avc":true}`, true},
		{"h264: true\navc: false", `{"H264":true,"AVC":false}`, false},
		{"avc: false\nh264: true", `{"avc":false,"h264":true}`, false},
		{"h264: false\navc: true", `{"H264":false,"AVC":true}`, true},
	} {
		for _, format := range []string{"yaml", "json"} {
			o := DefaultCodecOptions()
			var err error
			if format == "yaml" {
				err = yaml.Unmarshal([]byte(tc.yaml), &o)
			} else {
				err = json.Unmarshal([]byte(tc.json), &o)
			}
			if err != nil || o.AVC != tc.want || !o.Progressive || !o.Planar || !o.ClearCodec {
				t.Fatalf("%s %s: %+v %v", format, tc.yaml, o, err)
			}
			var data []byte
			if format == "yaml" {
				data, err = yaml.Marshal(o)
			} else {
				data, err = json.Marshal(o)
			}
			if err != nil || strings.Contains(strings.ToLower(string(data)), "h264") || !strings.Contains(strings.ToLower(string(data)), "avc") {
				t.Fatalf("noncanonical output: %s %v", data, err)
			}
		}
	}
}

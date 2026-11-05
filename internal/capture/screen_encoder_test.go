package capture

import "testing"

func TestScreenEncoderFrameLimit(t *testing.T) {
	for _, tc := range []struct {
		codec string
		want  int
	}{
		{"h264", 2}, {"hevc", 4},
	} {
		if got := screenEncoderFrameLimit(tc.codec); got != tc.want {
			t.Fatalf("codec=%s: got=%d want=%d", tc.codec, got, tc.want)
		}
	}
}

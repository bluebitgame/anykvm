package wsmedia

import "testing"

func TestVideoCodecPolicyAndUpdates(t *testing.T) {
	const h264, hevc, av1 = 1, 2, 4
	for _, request := range []struct {
		body      string
		supported int
	}{
		{`{}`, 0},
		{`{"h264":false}`, 0},
		{`{"h264":true}`, h264},
		{`{"hevc":true}`, hevc},
		{`{"av1":true}`, av1},
		{`{"h264":true,"hevc":false}`, h264},
		{`{"h264":true,"av1":false}`, h264},
		{`{"h264":true,"hevc":true}`, h264 | hevc},
		{`{"h264":true,"av1":true}`, h264 | av1},
		{`{"hevc":true,"av1":true}`, hevc | av1},
		{`{"h264":true,"hevc":true,"av1":true}`, h264 | hevc | av1},
	} {
		for initial := 0; initial < 8; initial++ {
			var got [3]bool
			called := false
			s := NewServer(Config{
				DisableH264: initial&h264 == 0,
				DisableHEVC: initial&hevc == 0,
				EnableAV1:   initial&av1 != 0,
				OnVideoCodecsChanged: func(h264, hevc, av1 bool) {
					got, called = [3]bool{h264, hevc, av1}, true
				},
			})
			// Exercise construction, toggling each policy, and clearing stale support.
			for stage, allowed := range []int{initial, initial ^ 7, 0} {
				if stage > 0 {
					s.UpdateVideoCodecs(allowed&h264 != 0, allowed&hevc != 0, allowed&av1 != 0)
				}
				called = false
				negotiated := allowed & request.supported
				want := [3]bool{negotiated&h264 != 0, negotiated&hevc != 0, negotiated&av1 != 0}
				if !s.handleHello([]byte(request.body)) || !called || got != want {
					t.Fatalf("request=%s initial=%03b stage=%d allowed=%03b: called=%v got=%v want=%v",
						request.body, initial, stage, allowed, called, got, want)
				}
			}
		}
	}
}

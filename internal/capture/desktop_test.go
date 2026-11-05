package capture

import "testing"

func TestLowResolutionScaleProtection(t *testing.T) {
	for _, tc := range []struct{ width, height, want int }{
		{1280, 720, 100}, {1680, 1050, 100}, {720, 1280, 200},
		{2560, 900, 100}, {1600, 1200, 200}, {1920, 1079, 100},
		{1919, 1080, 200}, {1920, 1080, 200}, {1080, 1920, 200}, {2560, 1440, 200},
	} {
		request := DesktopSize{Width: tc.width, Height: tc.height, RefreshRate: 60, ScalePercent: 200}
		protected := request.WithScaleProtection()
		if protected.ScalePercent != tc.want || protected.Width != request.Width || protected.Height != request.Height || protected.RefreshRate != 60 {
			t.Fatalf("request=%+v protected=%+v", request, protected)
		}
	}
	if got := (DesktopSize{Width: 1280, Height: 720}).WithScaleProtection(); got.ScalePercent != 100 {
		t.Fatal("omitted DPI did not receive low-resolution protection")
	}
}

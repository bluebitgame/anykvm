//go:build windows

package videoenc

import (
	"errors"
	"reflect"
	"testing"
)

func TestWindowsEncoderFallback(t *testing.T) {
	for _, tc := range []struct {
		name, codec, available string
		want                   []string
	}{
		{"vendor hardware first", "h264", "h264_amf", []string{"h264_nvenc", "h264_amf"}},
		{"missing FFmpeg", "h264", "mf-hardware", []string{"h264_nvenc", "h264_amf", "h264_qsv", "mf-hardware"}},
		{"system software before x264", "h264", "mf-software", []string{"h264_nvenc", "h264_amf", "h264_qsv", "mf-hardware", "mf-software"}},
		{"x264 last", "h264", "libx264", []string{"h264_nvenc", "h264_amf", "h264_qsv", "mf-hardware", "mf-software", "libx264"}},
		{"all fail", "h264", "", []string{"h264_nvenc", "h264_amf", "h264_qsv", "mf-hardware", "mf-software", "libx264"}},
		{"HEVC hardware", "hevc", "mf-hardware", []string{"hevc_nvenc", "hevc_amf", "hevc_qsv", "mf-hardware"}},
		{"HEVC has no software fallback", "hevc", "", []string{"hevc_nvenc", "hevc_amf", "hevc_qsv", "mf-hardware"}},
		{"AV1 hardware", "av1", "mf-hardware", []string{"av1_nvenc", "av1_amf", "av1_qsv", "mf-hardware"}},
		{"AV1 has no software fallback", "av1", "", []string{"av1_nvenc", "av1_amf", "av1_qsv", "mf-hardware"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			unavailable := errors.New("backend unavailable")
			open := func(name string) (Encoder, error) {
				calls = append(calls, name)
				if name == tc.available {
					return &probeEncoder{}, nil
				}
				return nil, unavailable
			}
			e, err := selectWindowsEncoder(Options{Codec: tc.codec}, []string{tc.codec + "_nvenc", tc.codec + "_amf", tc.codec + "_qsv"},
				func(_ Options, name string) (Encoder, error) { return open(name) },
				func(_ Options, hardware bool) (Encoder, error) {
					if hardware {
						return open("mf-hardware")
					}
					return open("mf-software")
				}, func(_ Options, name, _ string) (Encoder, error) {
					if name != "libx264" {
						t.Fatalf("hardware encoder %s bypassed the vendor opener", name)
					}
					return open(name)
				})
			if !reflect.DeepEqual(calls, tc.want) || (e != nil) != (tc.available != "") {
				t.Fatalf("calls=%v encoder=%v error=%v", calls, e, err)
			}
			if tc.available == "" && !errors.Is(err, unavailable) {
				t.Fatalf("lost backend failures: %v", err)
			}
		})
	}
}

func TestWindowsDesktopAdapterSelection(t *testing.T) {
	for _, tc := range []struct {
		vendor uint32
		want   string
	}{
		{0x10de, "h264_nvenc"}, {0x1002, "h264_amf"}, {0x8086, "h264_qsv"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			// The matching output may be on a second card, with high LUID bits set.
			adapter := WindowsAdapter{LUID: 0xfedcba9876543210, VendorID: tc.vendor, Set: true}
			calls := 0
			e, err := selectWindowsEncoder(Options{Codec: "h264", WindowsAdapter: adapter}, []string{"h264_nvenc"},
				func(o Options, name string) (Encoder, error) {
					calls++
					if name != tc.want || o.WindowsAdapter != adapter {
						t.Fatalf("selected %s on %+v", name, o.WindowsAdapter)
					}
					return &probeEncoder{}, nil
				}, func(Options, bool) (Encoder, error) {
					t.Fatal("unexpected system fallback")
					return nil, ErrUnavailable
				},
				func(Options, string, string) (Encoder, error) {
					t.Fatal("unexpected library fallback")
					return nil, ErrUnavailable
				})
			if err != nil || e == nil || calls != 1 {
				t.Fatalf("encoder=%v calls=%d err=%v", e, calls, err)
			}
		})
	}
}

func TestWindowsDesktopCannotFallbackToUnboundHardware(t *testing.T) {
	for _, vendor := range []uint32{0x1002, 0xffff} {
		var boundCalls, compatibilityCalls, systemCalls int
		e, err := selectWindowsEncoder(Options{Codec: "av1", WindowsAdapter: WindowsAdapter{Set: true, VendorID: vendor}}, []string{"av1_nvenc"},
			func(o Options, name string) (Encoder, error) {
				if o.WindowsAdapter.Set {
					boundCalls++
					if name != "av1_amf" {
						t.Fatalf("wrong bound candidate %s", name)
					}
				} else {
					compatibilityCalls++
					if o.WindowsAdapter != (WindowsAdapter{}) {
						t.Fatal("stale adapter identity on compatibility backend")
					}
				}
				return nil, ErrUnavailable
			}, func(o Options, hardware bool) (Encoder, error) {
				systemCalls++
				return &probeEncoder{}, nil
			}, func(Options, string, string) (Encoder, error) {
				t.Fatal("unexpected library fallback")
				return nil, ErrUnavailable
			})
		wantBound := 0
		if vendor == 0x1002 {
			wantBound = 1
		}
		if e != nil || err == nil || boundCalls != wantBound || compatibilityCalls != 0 || systemCalls != 1 {
			t.Fatalf("bound=%d compatibility=%d system=%d err=%v", boundCalls, compatibilityCalls, systemCalls, err)
		}
	}
}

func TestWindowsRDPRejectsUnverifiedRangeFallback(t *testing.T) {
	o := Options{Codec: "h264", LegacyQSVRDP: true, WindowsAdapter: WindowsAdapter{Set: true, VendorID: 0x8086}}
	e, err := selectWindowsEncoder(o, nil, func(Options, string) (Encoder, error) { return nil, ErrUnavailable },
		func(Options, bool) (Encoder, error) {
			t.Fatal("RDP range contract lost on system fallback")
			return nil, ErrUnavailable
		},
		func(Options, string, string) (Encoder, error) {
			t.Fatal("RDP range contract lost on library fallback")
			return nil, ErrUnavailable
		})
	if e != nil || err == nil {
		t.Fatal("accepted an unverified RDP range")
	}
}

type desktopSoftwareProbe struct{ probeEncoder }

func (*desktopSoftwareProbe) desktopSoftwareEncoder() bool { return true }

func TestWindowsDesktopOnlyAllowsExplicitSoftwareFallback(t *testing.T) {
	for _, software := range []bool{false, true} {
		adapter := WindowsAdapter{Set: true, VendorID: 0x8086, LUID: 7}
		var libraries int
		e, err := selectWindowsEncoder(Options{Codec: "h264", WindowsAdapter: adapter}, []string{"h264_nvenc"},
			func(o Options, name string) (Encoder, error) {
				if o.WindowsAdapter != adapter || name != "h264_qsv" {
					t.Fatal("desktop attempted unbound or foreign hardware")
				}
				return nil, ErrUnavailable
			}, func(Options, bool) (Encoder, error) {
				return nil, ErrUnavailable
			}, func(o Options, name, _ string) (Encoder, error) {
				libraries++
				if o.WindowsAdapter != adapter || name != "libx264" {
					t.Fatal("desktop requested a hardware library encoder")
				}
				if software {
					return &desktopSoftwareProbe{}, nil
				}
				return &probeEncoder{}, nil
			})
		if libraries != 1 || (e != nil) != software || (err == nil) != software {
			t.Fatalf("software=%t calls=%d encoder=%v err=%v", software, libraries, e, err)
		}
	}
}

type desktopTextureProbe struct{ probeEncoder }

func (*desktopTextureProbe) EncodeD3D11Texture(uintptr, int, bool) ([]byte, bool, error) {
	return nil, true, nil
}

func TestWindowsDesktopAllowsMediaFoundationGPUFallback(t *testing.T) {
	adapter := WindowsAdapter{Set: true, VendorID: 0x8086, LUID: 7}
	for _, codec := range []string{"h264", "hevc", "av1"} {
		e, err := selectWindowsEncoder(Options{Codec: codec, WindowsAdapter: adapter}, []string{codec + "_nvenc"},
			func(Options, string) (Encoder, error) { return nil, ErrUnavailable },
			func(o Options, hardware bool) (Encoder, error) {
				if !hardware || o.WindowsAdapter != adapter {
					t.Fatal("Media Foundation lost the capture adapter or hardware mode")
				}
				return &desktopTextureProbe{}, nil
			}, func(Options, string, string) (Encoder, error) {
				t.Fatal("software selected before Media Foundation texture fallback")
				return nil, ErrUnavailable
			})
		if err != nil || e == nil {
			t.Fatalf("codec %s rejected Media Foundation texture input: %v", codec, err)
		}
	}
}

package rdp

import (
	"bytes"
	"fmt"
	"log"
	"regexp"
	"strings"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

func captureInputDiagnostics(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	old := log.Writer()
	log.SetOutput(&output)
	logging.Configure(false, true)
	t.Cleanup(func() { log.SetOutput(old); logging.Configure(false, false) })
	return &output
}

func diagnosticFixture(t *testing.T, force bool) (*inputState, *sourceSession, *dvcRecordingConn, *bytes.Buffer) {
	t.Helper()
	output := captureInputDiagnostics(t)
	i := &inputState{forceUnicodeScancodes: force}
	i.startInputDiagnostics("diagnostic-test")
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	s := &sourceSession{conn: conn, streamID: 42, graphicsOptions: &capture.RDPGFXOptions{InputTrace: i.currentInputTrace}}
	i.hid = &SourceClient{s: s}
	output.Reset()
	return i, s, conn, output
}

func TestKeyboardDiagnosticsSpaceConversionAndCorrelation(t *testing.T) {
	for _, force := range []bool{false, true} {
		for _, fast := range []bool{false, true} {
			t.Run(fmt.Sprintf("force=%t/fast=%t", force, fast), func(t *testing.T) {
				i, _, conn, output := diagnosticFixture(t, force)
				for _, release := range []bool{false, true} {
					var err error
					if fast {
						err = i.fast(fastUnicode([]uint16{0x20}, release))
					} else {
						err = i.slow(slowUnicode([]uint16{0x20}, release))
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				got := readTextWire(t, conn)
				if len(got) != 2 {
					t.Fatal("Space event count changed", got)
				}
				if force {
					if got[0] != (textWireEvent{4, 0, 0x39}) || got[1] != (textWireEvent{4, 0x8000, 0x39}) {
						t.Fatal("Space did not become scan 0x39", got)
					}
				} else if got[0] != (textWireEvent{5, 0, 0x20}) || got[1] != (textWireEvent{5, 0x8000, 0x20}) {
					t.Fatal("Space Unicode changed", got)
				}
				text := output.String()
				path := "slow"
				if fast {
					path = "fast"
				}
				if !strings.Contains(text, "path="+path+" key=space kind=unicode unit=U+0020") || !strings.Contains(text, fmt.Sprintf("force_scancode=%t", force)) {
					t.Fatal(text)
				}
				ids := regexp.MustCompile(`keydiag event=(\d+) stage=receive`).FindAllStringSubmatch(text, -1)
				if len(ids) != 2 {
					t.Fatal("missing received directions", text)
				}
				for n, expected := range []int{1, 1} {
					if force {
						if n == 0 {
							expected = 2
						} else {
							expected = 0
						}
					}
					prefix := "keydiag event=" + ids[n][1] + " "
					if strings.Count(text, prefix+"stage=send") != expected || !strings.Contains(text, prefix+fmt.Sprintf("stage=handled forwarded_events=%d error=<nil>", expected)) {
						t.Fatal("incorrect upstream event correlation", text)
					}
				}
				if force && !strings.Contains(text, "stage=convert mode=unicode_scancode hid=0x2c scan=0x39 extended=false") {
					t.Fatal(text)
				}
				if i.currentInputTrace() != nil {
					t.Fatal("trace leaked to another event")
				}
			})
		}
	}
}

func TestKeyboardDiagnosticsScopeExpiryAndArrowFlags(t *testing.T) {
	i, _, _, output := diagnosticFixture(t, false)
	for _, r := range []uint16{'A', 0x4e2d, 0xff21} {
		if err := i.unicodeKey(r, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := i.key(0x1e, 0); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatal("logged input outside requested scope", output.String())
	}
	for _, flags := range []uint16{0x100, 0x8100} {
		if err := i.keyPath(0x48, flags, "fast"); err != nil {
			t.Fatal(err)
		}
	}
	for _, fragment := range []string{"key=up", "scan=0x48 flags=0x0100 extended=true action=down", "scan=0x48 flags=0x8100 extended=true action=up", "stage=send source_stream=42"} {
		if !strings.Contains(output.String(), fragment) {
			t.Fatal(fragment, output.String())
		}
	}
	output.Reset()
	i.forceUnicodeScancodes = true
	i.diagnosticUntil = time.Now().Add(-time.Second)
	if err := i.unicodeKey(' ', false); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatal("expired diagnostics recorded input")
	}
	if i.currentInputTrace() != nil {
		t.Fatal("expired trace remained active")
	}
}

func TestKeyboardDiagnosticsConvertedKeysAndWriteFailure(t *testing.T) {
	i, s, _, output := diagnosticFixture(t, true)
	if err := i.unicodeKey('A', false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "unit=U+0041") || strings.Count(output.String(), "stage=send") != 4 {
		t.Fatal("missing generated Shift/stroke events", output.String())
	}
	output.Reset()
	s.conn = &failingTextConn{dvcRecordingConn: dvcRecordingConn{Conn: sourceDiscardConn{}}}
	if err := i.unicodeKey(' ', false); err == nil {
		t.Fatal("ignored failed upstream write")
	}
	if !strings.Contains(output.String(), "write_ok=false error=injected text write failure") || !strings.Contains(output.String(), "stage=handled forwarded_events=2 error=injected text write failure") {
		t.Fatal("write failure was reported as successful forwarding", output.String())
	}
	if i.currentInputTrace() != nil {
		t.Fatal("failed write leaked trace")
	}
}

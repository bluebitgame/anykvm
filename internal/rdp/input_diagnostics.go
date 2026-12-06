package rdp

import (
	"fmt"
	"sync/atomic"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

const inputDiagnosticWindow = 5 * time.Minute

var inputDiagnosticSequence atomic.Uint64

func keyboardDiagnosticName(kind, value uint16) string {
	if kind == 4 {
		switch value {
		case 0x48:
			return "up"
		case 0x50:
			return "down"
		case 0x4b:
			return "left"
		case 0x4d:
			return "right"
		case 0x39:
			return "space"
		}
	} else if kind == 5 {
		switch value {
		case 0x2191, 0xf700:
			return "up"
		case 0x2193, 0xf701:
			return "down"
		case 0x2190, 0xf702:
			return "left"
		case 0x2192, 0xf703:
			return "right"
		case 0x20, 0xa0, 0x3000:
			return "space"
		}
	}
	return ""
}

func (i *inputState) startInputDiagnostics(peer string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.diagnosticPeer, i.diagnosticUntil = peer, time.Now().Add(inputDiagnosticWindow)
	logging.Debugf("rdp: keydiag peer=%q started window_seconds=300 force_scancode=%t ios_client=%t scope=force-conversions,arrows,space", peer, i.forceUnicodeScancodes, i.iosClient)
}

func (i *inputState) currentInputTrace() *capture.RDPInputTrace { return i.inputTrace.Load() }

// Called with i.mu held. Only numeric codes in the requested scope are logged;
// no packet bodies or committed-text strings are dumped.
func (i *inputState) beginInputTrace(kind, value, flags uint16, path string) *capture.RDPInputTrace {
	if !logging.DebugEnabled() || i.diagnosticUntil.IsZero() || time.Now().After(i.diagnosticUntil) {
		return nil
	}
	_, _, mapped := unicodeScancode(rune(value))
	convert := kind == 5 && i.forceUnicodeScancodes && (mapped || i.iosClient && iosOptionFunctionKey(value) != 0)
	key := keyboardDiagnosticName(kind, value)
	if key == "" && !convert {
		return nil
	}
	if key == "" {
		key = "force_conversion"
	}
	t := &capture.RDPInputTrace{ID: inputDiagnosticSequence.Add(1), Peer: i.diagnosticPeer, Path: path}
	i.inputTrace.Store(t)
	logging.Debugf("rdp: keydiag event=%d stage=receive peer=%q path=%s key=%s %s force_scancode=%t convert=%t backend_ready=%t", t.ID, t.Peer, path, key, diagnosticWireEvent(kind, value, flags), i.forceUnicodeScancodes, convert, i.hid != nil)
	return t
}

func (i *inputState) finishInputTrace(t *capture.RDPInputTrace, err *error) {
	i.inputTrace.Store(nil)
	logging.Debugf("rdp: keydiag event=%d stage=handled forwarded_events=%d error=%v", t.ID, t.Forwarded.Load(), *err)
}

func (i *inputState) traceConversion(code uint8, shift bool, mode string) {
	if t := i.currentInputTrace(); t != nil {
		scan, valid := sourceScan(code)
		logging.Debugf("rdp: keydiag event=%d stage=convert mode=%s hid=0x%02x scan=0x%02x extended=%t shift=%t scan_valid=%t", t.ID, mode, code, scan&0xff, scan&0x100 != 0, shift, valid)
	}
}

func diagnosticWireEvent(kind, value, flags uint16) string {
	action := "down"
	if flags&0x8000 != 0 {
		action = "up"
	}
	if kind == 5 {
		return fmt.Sprintf("kind=unicode unit=U+%04X flags=0x%04x action=%s", value, flags, action)
	}
	return fmt.Sprintf("kind=scancode scan=0x%02x flags=0x%04x extended=%t action=%s", value, flags, flags&0x100 != 0, action)
}

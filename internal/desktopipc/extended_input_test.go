package desktopipc

import (
	"anykvm/internal/hid"
	"errors"
	"testing"
)

func TestExtendedInputDesktopTransitionDoesNotRequestMouseFallback(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := b.Device("screen:0")
	p := make([]byte, 28)
	p[0] = 1
	event := hid.ExtendedInput{Kind: hid.InputTouch, Data: p}
	if err := d.SendExtendedInput(event); err != nil {
		t.Fatal("transition requested replay through mouse fallback", err)
	}
	stop := connectTestWorker(t, b, 1)
	defer close(stop)
	if err := d.SendExtendedInput(event); !errors.Is(err, hid.ErrExtendedInputUnsupported) {
		t.Fatal("live backend failure did not permit fallback", err)
	}
	if err := b.ResetCredentials(); err != nil {
		t.Fatal(err)
	}
	if err := d.SendExtendedInput(event); err != nil {
		t.Fatal("revoked worker requested fallback", err)
	}
}

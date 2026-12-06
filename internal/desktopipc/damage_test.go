package desktopipc

import (
	"anykvm/internal/jpegcodec"
	"bytes"
	"encoding/gob"
	"image"
	"net/rpc"
	"reflect"
	"testing"
	"time"
)

func TestDesktopDamageWireOwnership(t *testing.T) {
	d := &jpegcodec.DesktopDamage{Stream: 8, Previous: 4, Sequence: 5, SourceWidth: 128, SourceHeight: 64, Valid: true,
		Rects:  []image.Rectangle{image.Rect(0, 0, 128, 64)},
		Window: &jpegcodec.DesktopWindow{ID: 9, Bounds: image.Rect(64, 0, 128, 64)}, Copy: &jpegcodec.DesktopCopy{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 0, 128, 64)}, CopyPrevious: 4}
	want := cloneDamage(d)
	reply := VideoReply{Damage: cloneDamage(d)}
	d.Rects[0] = image.Rectangle{}
	d.Window.Bounds = image.Rectangle{}
	d.Copy.Source = image.Rectangle{}
	var wire bytes.Buffer
	if err := gob.NewEncoder(&wire).Encode(reply); err != nil {
		t.Fatal(err)
	}
	var got VideoReply
	if err := gob.NewDecoder(&wire).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Damage, want) {
		t.Fatalf("damage ownership/wire changed: %+v", got.Damage)
	}
}

type DamageTestWorker struct {
	TestDesktop
	sequence uint64
}

func (w *DamageTestWorker) Video(o VideoOptions, r *VideoReply) error {
	w.sequence++
	w.TestDesktop.Video(o, r)
	if o.DesktopDamage {
		r.Damage = &jpegcodec.DesktopDamage{Stream: 1, Previous: w.sequence - 1, Sequence: w.sequence, SourceWidth: 1, SourceHeight: 1, Valid: true}
	}
	return nil
}

func TestDesktopDamageRPC(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	stop := make(chan struct{})
	defer close(stop)
	env := b.Environment()
	go func() {
		_ = Serve(env[AddressEnv], env[TokenEnv], &DamageTestWorker{TestDesktop: TestDesktop{Value: 1}}, stop)
	}()
	d := b.Device("screen:0")
	d.SetDesktopDamage(true)
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	deadline := time.AfterFunc(5*time.Second, func() { b.Close() })
	defer deadline.Stop()
	var state jpegcodec.DesktopDamageState
	for seq := uint64(1); seq <= 2; seq++ {
		f, err := d.Capture()
		if err != nil || f == nil {
			t.Fatalf("RPC capture: %v", err)
		}
		if f.Damage == nil || f.Damage.Sequence != seq || (seq == 2 && !state.Continuous(f.Damage)) {
			t.Fatalf("lost RPC damage: %+v", f.Damage)
		}
		state.Commit(f.Damage)
		f.Release()
	}
	d.SetDesktopDamage(false)
	f, err := d.Capture()
	if err != nil || f == nil {
		t.Fatalf("RPC capture: %v", err)
	}
	defer f.Release()
	if f.Damage != nil {
		t.Fatal("damage option change was not forwarded")
	}
}

func TestDesktopDamageWorkerEpochs(t *testing.T) {
	d := &Device{}
	a, b := &rpc.Client{}, &rpc.Client{}
	in := &jpegcodec.DesktopDamage{Stream: 1, Sequence: 1}
	first := d.mapDamage(in, a, 1).Stream
	if d.mapDamage(in, a, 1).Stream != first {
		t.Fatal("continuous worker changed stream")
	}
	for _, tc := range []struct {
		client     *rpc.Client
		id, source uint64
	}{{b, 1, 1}, {b, 2, 1}, {b, 2, 2}} {
		in.Stream = tc.source
		next := d.mapDamage(in, tc.client, tc.id).Stream
		if next == first || next == 0 {
			t.Fatal("worker/device/source transition reused stream")
		}
		first = next
	}
	d.mapDamage(nil, b, 2)
	if d.mapDamage(in, b, 2).Stream == first {
		t.Fatal("metadata gap preserved epoch")
	}
	if in.Stream != 2 {
		t.Fatal("rewrote capture metadata")
	}
}

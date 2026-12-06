package videoenc

import (
	"encoding/json"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestQSVExplicitZeroAndPrecedence(t *testing.T) {
	var o QSVOptions
	if err := yaml.Unmarshal([]byte("mode: cqp\nquality: 100\nqp: 0\nquality_vs_speed: 30\n"), &o); err != nil {
		t.Fatal(err)
	}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if o.defaultQP() != 1 || o.targetUsage() != 5 {
		t.Fatalf("controls lost: %+v", o)
	}
	o.Quality = 0
	if o.defaultQP() != 1 {
		t.Fatal("quality overrode explicit QP")
	}
	data, err := yaml.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	var restored QSVOptions
	if err := yaml.Unmarshal(data, &restored); err != nil || restored != o {
		t.Fatalf("round trip lost explicit zero: %s %+v %v", data, restored, err)
	}
	data, err = json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &restored); err != nil || restored != o {
		t.Fatalf("worker IPC lost explicit zero: %s %+v %v", data, restored, err)
	}
	for _, bad := range []QSVOptions{{Mode: "other"}, {Mode: "cbr", QPSet: true}, {Mode: "cqp", QP: 52}, {QualityVsSpeed: 101}, {Quality: -1}} {
		if bad.Validate() == nil {
			t.Fatalf("accepted invalid configuration: %+v", bad)
		}
	}
	if _, err := (PictureControl{QP: 12, QPSet: true}).qsvQP(QSVOptions{}); err == nil {
		t.Fatal("accepted picture QP in CBR")
	}
}

type qualityPipelineBase struct{ pipelineBase }

func (*qualityPipelineBase) ValidatePictureControl(p PictureControl) (int, error) {
	return p.qsvQP(QSVOptions{Mode: "cqp"})
}

func TestQSVQueuedPictureControls(t *testing.T) {
	gate := make(chan struct{})
	jobs := make(chan textureJob, 2)
	base := &qualityPipelineBase{}
	e := newNativeTexturePipeline(base, func(j textureJob) (bool, error) { <-gate; jobs <- j; return true, nil }, func(bool) (*Packet, error) { return nil, nil })
	for i, qp := range []int{12, 40} {
		control := PictureControl{QP: qp, QPSet: true}
		if ok, err := e.SubmitD3D11TextureControlled(uintptr(i+1), 0, uint64(i+1), i == 0, control, func() {}); !ok || err != nil {
			t.Fatal(ok, err)
		}
		control.QP = 51 // mutation after admission must not change the queued picture
	}
	if ok, err := e.SubmitD3D11TextureControlled(3, 0, 3, false, PictureControl{QP: 52, QPSet: true}, func() { t.Error("rejected input released") }); ok || err == nil {
		t.Fatal("accepted invalid control")
	}
	close(gate)
	for i, qp := range []int{12, 40} {
		select {
		case j := <-jobs:
			if j.id != uint64(i+1) || j.qp != qp || j.force != (i == 0) {
				t.Fatalf("picture controls crossed: %+v", j)
			}
		case <-time.After(time.Second):
			t.Fatal("queued picture was not submitted")
		}
	}
	e.Close()
}

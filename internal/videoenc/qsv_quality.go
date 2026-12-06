package videoenc

import (
	"encoding/json"
	"fmt"
	"sync/atomic"

	"gopkg.in/yaml.v3"
)

// QSVOptions configures native Windows H.264. Zero values preserve CBR and
// best speed. Set flags distinguish an explicit zero from an omitted control.
type QSVOptions struct {
	Mode           string `yaml:"mode,omitempty" json:"mode,omitempty"`
	Quality        int    `yaml:"quality,omitempty" json:"quality,omitempty"`
	QualitySet     bool   `yaml:"-" json:"-"`
	QP             int    `yaml:"qp,omitempty" json:"qp,omitempty"`
	QPSet          bool   `yaml:"-" json:"-"`
	QualityVsSpeed int    `yaml:"quality_vs_speed,omitempty" json:"quality_vs_speed,omitempty"`
	SpeedSet       bool   `yaml:"-" json:"-"`
}

func (o QSVOptions) values() map[string]any {
	v := make(map[string]any)
	if o.Mode != "" {
		v["mode"] = o.Mode
	}
	if o.QualitySet || o.Quality != 0 {
		v["quality"] = o.Quality
	}
	if o.QPSet || o.QP != 0 {
		v["qp"] = o.QP
	}
	if o.SpeedSet || o.QualityVsSpeed != 0 {
		v["quality_vs_speed"] = o.QualityVsSpeed
	}
	return v
}

func (o QSVOptions) MarshalYAML() (any, error)    { return o.values(), nil }
func (o QSVOptions) MarshalJSON() ([]byte, error) { return json.Marshal(o.values()) }

func (o *QSVOptions) UnmarshalJSON(data []byte) error {
	type plain QSVOptions
	var next plain
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	_, next.QualitySet = values["quality"]
	_, next.QPSet = values["qp"]
	_, next.SpeedSet = values["quality_vs_speed"]
	*o = QSVOptions(next)
	return nil
}

// UnmarshalYAML preserves explicit zero controls without requiring *_set keys.
func (o *QSVOptions) UnmarshalYAML(node *yaml.Node) error {
	type plain QSVOptions
	var next plain
	if err := node.Decode(&next); err != nil {
		return err
	}
	*o = QSVOptions(next)
	for i := 0; i+1 < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "quality":
			o.QualitySet = true
		case "qp":
			o.QPSet = true
		case "quality_vs_speed":
			o.SpeedSet = true
		}
	}
	return nil
}

func (o QSVOptions) Validate() error {
	if o.Mode != "" && o.Mode != "cbr" && o.Mode != "cqp" {
		return fmt.Errorf("qsv.mode must be cbr or cqp")
	}
	if o.Quality < 0 || o.Quality > 100 || o.QualityVsSpeed < 0 || o.QualityVsSpeed > 100 || o.QP < 0 || o.QP > 51 {
		return fmt.Errorf("qsv quality/speed must be 0..100 and qp must be 0..51")
	}
	if o.Mode != "cqp" && (o.QualitySet || o.QPSet || o.Quality != 0 || o.QP != 0) {
		return fmt.Errorf("qsv quality and qp require mode cqp")
	}
	return nil
}

func (o QSVOptions) targetUsage() int {
	if !o.SpeedSet && o.QualityVsSpeed == 0 {
		return 7
	}
	return 7 - (o.QualityVsSpeed*6+50)/100
}

func (o QSVOptions) defaultQP() int {
	if o.QPSet || o.QP != 0 {
		return max(1, o.QP)
	}
	quality := 70 // QsvMft's default; CQP remains an explicit opt-in here.
	if o.QualitySet || o.Quality != 0 {
		quality = o.Quality
	}
	return 51 - (quality*50+50)/100
}

var qsvDefaults atomic.Value

// SetQSVOptions applies to new local Windows Intel AVC sessions. Streams with
// negotiated encoding options retain CBR even if local defaults select CQP.
func SetQSVOptions(o QSVOptions) { qsvDefaults.Store(o) }
func QSVDefaults() QSVOptions {
	if o := qsvDefaults.Load(); o != nil {
		return o.(QSVOptions)
	}
	return QSVOptions{}
}

// PictureControl is copied with each accepted picture, including queued jobs.
// QP overrides the session quality only for this picture in CQP mode.
type PictureControl struct {
	QP    int
	QPSet bool
}

func (p PictureControl) qsvQP(o QSVOptions) (int, error) {
	if !p.QPSet {
		return -1, nil
	}
	if o.Mode != "cqp" || p.QP < 0 || p.QP > 51 {
		return 0, fmt.Errorf("picture QP requires CQP mode and a value in 0..51")
	}
	return max(1, p.QP), nil
}

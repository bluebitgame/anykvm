package rdp

import (
	"bytes"
	"encoding/asn1"
	"testing"
)

func TestSourceSPNEGOCompletionValidation(t *testing.T) {
	mic := bytes.Repeat([]byte{7}, 16)
	valid := wrapNTLM(nil, true, mic)
	if got, err := sourceSPNEGOComplete(valid); err != nil || !bytes.Equal(got, mic) {
		t.Fatalf("valid completion rejected: %v", err)
	}
	state, _ := asn1.Marshal(asn1.Enumerated(0))
	field := berValue([]byte{0xa0}, state)
	duplicate := berValue([]byte{0xa1}, berValue([]byte{0x30}, join(field, field)))
	for name, token := range map[string][]byte{
		"incomplete negotiation": wrapNTLM(ntlmSignature, false),
		"short MIC":              wrapNTLM(nil, true, mic[:15]),
		"duplicate state":        duplicate,
		"trailing bytes":         join(valid, []byte{0}),
		"truncated":              valid[:len(valid)-1],
		"raw NTLM":               ntlmSignature,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := sourceSPNEGOComplete(token); err == nil {
				t.Fatal("invalid server completion accepted")
			}
		})
	}
}

package rdp

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"

	"anykvm/internal/clipboard"
)

func TestRegisteredPNGRequiresCompleteImage(t *testing.T) {
	valid := testClipboardPNG(t)
	damaged := bytes.Clone(valid)
	at := bytes.Index(damaged, []byte("IDAT"))
	if at < 0 {
		t.Fatal("fixture lacks IDAT")
	}
	damaged[at+4] ^= 0xff
	for name, data := range map[string][]byte{"valid": valid, "missing-IEND": valid[:len(valid)-12], "damaged-IDAT": damaged} {
		t.Run(name, func(t *testing.T) {
			got, err := encodedClipboardImageToPNG(data, clipPNGName)
			if name == "valid" {
				if err != nil || !bytes.Equal(got, valid) {
					t.Fatal("valid PNG changed", err)
				}
			} else if err == nil || got != nil {
				t.Fatal("incomplete image accepted")
			}
		})
	}
	oversized := bytes.Clone(valid)
	binary.BigEndian.PutUint32(oversized[16:], 8192)
	binary.BigEndian.PutUint32(oversized[20:], 8192)
	binary.BigEndian.PutUint32(oversized[29:], crc32.ChecksumIEEE(oversized[12:29]))
	if err := validateClipboardPNG(oversized); err == nil || !strings.Contains(err.Error(), "memory limit") {
		t.Fatal("PNG allocation budget not checked before decode", err)
	}
}

func TestRejectedPNGPreservesOtherClipboardFormats(t *testing.T) {
	valid := testClipboardPNG(t)
	b := &richImageMemoryClipboard{memoryClipboard: memoryClipboard{revision: 1}, html: []byte("<b>keep</b>"), rtf: []byte("{\\rtf1 keep}")}
	c, _, conn := clipboardTestClient(t)
	c.s.cfg.Clipboard = b
	c.s.cfg.ClipboardOptions = &clipboard.Options{Images: clipboard.ClientToServer}
	c.clipboard.longNames = true
	const format = 0xc147
	if err := c.handleClipboard(clipPDU(clipFormatList, 0, clipboardFormatList(true, []clipboardFormat{{format, clipPNGName}}))); err != nil {
		t.Fatal(err)
	}
	clipboardPackets(t, conn)
	if err := c.handleClipboard(clipPDU(clipDataResponse, clipOK, valid[:len(valid)-12])); err != nil {
		t.Fatal(err)
	}
	if b.revision != 1 || b.image != nil || string(b.html) != "<b>keep</b>" || string(b.rtf) != "{\\rtf1 keep}" {
		t.Fatal("invalid image overwrote valid clipboard formats")
	}
}

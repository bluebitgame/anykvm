//go:build cgo

package gamestream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"testing"
)

func TestVideoBlocksMatchWholeFrameWire(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		var want, got videoPacketizer
		if encrypted {
			block, _ := aes.NewCipher([]byte("0123456789abcdef"))
			want.gcm, _ = cipher.NewGCM(block)
			got.gcm, _ = cipher.NewGCM(block)
		}
		data := make([]byte, 700000)
		for i := range data {
			data[i] = byte(i * 31)
		}
		full, err := want.packBatch(data, true, 98765, 1408, 2)
		if err != nil {
			t.Fatal(err)
		}
		var packets [][]byte
		blocks := 0
		_, err = got.packIntoBlocks(data, true, 98765, 1408, 2, true, func(b *packetBatch) error {
			defer b.Release()
			blocks++
			if blocks == 1 && got.sequence == want.sequence {
				t.Fatal("first block waited for the entire picture")
			}
			if b.count != 1 {
				t.Fatal("more than one block handed off")
			}
			for _, p := range b.packets {
				packets = append(packets, bytes.Clone(p))
			}
			return nil
		})
		if err != nil || blocks < 2 || len(packets) != len(full.packets) {
			t.Fatal(blocks, err)
		}
		for i := range packets {
			if !bytes.Equal(packets[i], full.packets[i]) {
				t.Fatalf("encrypted=%v packet=%d changed", encrypted, i)
			}
		}
		full.Release()
	}
}
func TestVideoBlocksAbortBeforePackingRemainder(t *testing.T) {
	failure := errors.New("send failed")
	var v videoPacketizer
	calls := 0
	_, err := v.packIntoBlocks(make([]byte, 700000), true, 10, 1408, 2, true, func(b *packetBatch) error { defer b.Release(); calls++; return failure })
	if !errors.Is(err, failure) || calls != 1 || v.sequence > 255 {
		t.Fatalf("continued after failure: calls=%d sequence=%d err=%v", calls, v.sequence, err)
	}
}

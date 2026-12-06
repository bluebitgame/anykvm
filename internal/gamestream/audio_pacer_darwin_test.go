//go:build darwin && cgo

package gamestream

import (
	"encoding/binary"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestNativeAudioPacerSurvivesProducerStall(t *testing.T) {
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	pacer, err := newAudioPacer(sender, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer pacer.Close()
	peer := receiver.LocalAddr().(*net.UDPAddr)
	received := make(chan error, 1)
	go func() {
		buffer := make([]byte, 64)
		receiver.SetReadDeadline(time.Now().Add(3 * time.Second))
		for seq := 0; seq < 80; seq++ {
			n, _, err := receiver.ReadFromUDP(buffer)
			if err != nil {
				received <- err
				return
			}
			if n != 12 || binary.BigEndian.Uint16(buffer[2:]) != uint16(seq) {
				received <- fmt.Errorf("unexpected audio sequence %d", seq)
				return
			}
		}
		received <- nil
	}()
	send := func(seq int) {
		packet := make([]byte, 12)
		packet[0] = 0x80
		packet[1] = 97
		binary.BigEndian.PutUint16(packet[2:], uint16(seq))
		if err := pacer.Send(packet, peer); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		send(i)
	}
	// The socket clock continues while the Go producer is paused.
	pacer.Rebase()
	queued, err := pacer.Stats()
	if err != nil || queued.queued != 40 {
		t.Fatalf("clock rebase discarded queued audio: %+v %v", queued, err)
	}
	time.Sleep(450 * time.Millisecond)
	for i := 40; i < 80; i++ {
		send(i)
	}
	if err := <-received; err != nil {
		t.Fatal(err)
	}
	stats, err := pacer.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.opus != 80 || stats.queued != 0 || stats.maxGap > 150 {
		t.Fatalf("native audio pacing interrupted: %+v", stats)
	}
}

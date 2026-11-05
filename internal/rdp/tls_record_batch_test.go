package rdp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestTLSRecordBatchBoundedAndExact(t *testing.T) {
	wire := &graphicsRecordingConn{limit: 127}
	batch := &tlsRecordBatch{Conn: wire}
	prefix := []byte("unbuffered handshake")
	if _, err := batch.Write(prefix); err != nil {
		t.Fatal(err)
	}
	expected := bytes.Clone(prefix)
	for frame := 0; frame < 2; frame++ {
		batch.begin()
		for i := 0; i < tlsRecordBatchLimit/(16384+22)+3; i++ {
			record := bytes.Repeat([]byte{byte(31 + i)}, 16384+22)
			expected = append(expected, record...)
			if n, err := batch.Write(record); err != nil || n != len(record) {
				t.Fatal(n, err)
			}
		}
		if err := batch.end(); err != nil {
			t.Fatal(err)
		}
		if len(batch.buffer) != 0 || cap(batch.buffer) != tlsRecordBatchLimit {
			t.Fatal("ciphertext storage was not reused")
		}
	}
	if wire.largest > tlsRecordBatchLimit || !bytes.Equal(wire.data.Bytes(), expected) {
		t.Fatal("record bytes or write bound changed")
	}
	tail := []byte("immediate control")
	before := wire.data.Len()
	if _, err := batch.Write(tail); err != nil || wire.data.Len() != before+len(tail) {
		t.Fatal("control output was delayed", err)
	}
}
func TestTLSRecordBatchPropagatesFlushFailure(t *testing.T) {
	failed := errors.New("socket failure")
	wire := &graphicsRecordingConn{}
	wire.onWrite = func([]byte) error { return failed }
	batch := &tlsRecordBatch{Conn: wire}
	batch.begin()
	if _, err := batch.Write([]byte("record")); err != nil {
		t.Fatal(err)
	}
	if err := batch.end(); !errors.Is(err, failed) {
		t.Fatal("flush error lost", err)
	}
	if _, err := batch.Write([]byte("later")); !errors.Is(err, failed) {
		t.Fatal("failed connection was reused", err)
	}
	if batch.active || len(batch.buffer) != 0 {
		t.Fatal("failed batch retained pending output")
	}
}
func TestTLSRecordBatchCloseUnblocksFlush(t *testing.T) {
	raw, peer := net.Pipe()
	defer peer.Close()
	batch := &tlsRecordBatch{Conn: raw}
	batch.begin()
	if _, err := batch.Write(make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- batch.end() }()
	if err := batch.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed flush succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("Close waited for a blocked batch")
	}
}
func TestGraphicsTLSRecordBatchStream(t *testing.T) {
	certificate := testNLACertificate(t)
	payload := bytes.Repeat([]byte{0x6c}, 256<<10)
	expected := &graphicsRecordingConn{}
	if err := legacyGraphicsSend(&client{conn: expected, data: clientData{dvc: 1004}}, payload); err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(fmt.Sprintf("TLS%x", version), func(t *testing.T) {
			raw, peer := net.Pipe()
			defer raw.Close()
			defer peer.Close()
			raw.SetDeadline(time.Now().Add(5 * time.Second))
			peer.SetDeadline(time.Now().Add(5 * time.Second))
			wire := &graphicsTLSWireConn{Conn: raw}
			batch := &tlsRecordBatch{Conn: wire}
			server := tls.Server(batch, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: version, MaxVersion: version})
			consumer := tls.Client(peer, &tls.Config{InsecureSkipVerify: true, MinVersion: version, MaxVersion: version})
			handshake := make(chan error, 1)
			go func() { handshake <- server.Handshake() }()
			if err := consumer.Handshake(); err != nil {
				t.Fatal(err)
			}
			if err := <-handshake; err != nil {
				t.Fatal(err)
			}
			wire.writes, wire.largest = 0, 0
			client := &client{conn: server, tlsWire: batch, data: clientData{dvc: 1004}}
			sent := make(chan error, 1)
			go func() { sent <- client.sendGFX(payload) }()
			got := make([]byte, expected.data.Len())
			if _, err := io.ReadFull(consumer, got); err != nil {
				t.Fatal(err)
			}
			if err := <-sent; err != nil || !bytes.Equal(got, expected.data.Bytes()) {
				t.Fatal("decrypted GFX stream changed", err)
			}
			if wire.largest > tlsRecordBatchLimit || wire.writes >= expected.writes/2 {
				t.Fatal("ciphertext batching bound or coalescing failed", wire.writes, wire.largest)
			}
			if batch.active || len(batch.buffer) != 0 {
				t.Fatal("graphics write left records pending")
			}
		})
	}
}

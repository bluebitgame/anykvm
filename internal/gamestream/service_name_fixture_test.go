package gamestream

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

// The enclosing fixture selects its loopback Target before this handshake.
func verifyInstalledServiceVNCName(t *testing.T, addr, name string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	read := func(n int) []byte {
		t.Helper()
		data := make([]byte, n)
		if _, err := io.ReadFull(conn, data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	if string(read(12)) != "RFB 003.008\n" {
		t.Fatal("unexpected VNC version")
	}
	if _, err := conn.Write([]byte("RFB 003.008\n")); err != nil {
		t.Fatal(err)
	}
	types := read(int(read(1)[0]))
	if !bytes.Contains(types, []byte{1}) {
		t.Fatal("loopback VNC fixture requires no authentication")
	}
	if _, err := conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(read(4)) != 0 {
		t.Fatal("VNC security negotiation failed")
	}
	if _, err := conn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	init := read(24)
	n := int(binary.BigEndian.Uint32(init[20:]))
	if n > 1024 || string(read(n)) != name {
		t.Fatal("VNC shared desktop name mismatch")
	}
	t.Logf("installed_service_VNC_desktop_name=%q", name)
}

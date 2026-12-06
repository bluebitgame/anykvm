package scrcpy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A subprocess fake works on Windows as well as Unix and exercises actual
// CommandContext cancellation, pipe closure and process reaping.
func TestADBHelperProcess(t *testing.T) {
	dir := os.Getenv("ANYKVM_ADB_HELPER")
	if dir == "" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	if len(args) > 1 && args[0] == "-s" {
		args = args[2:]
	}
	mode := os.Getenv("ANYKVM_ADB_MODE")
	write := func(name, value string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			os.Exit(3)
		}
	}
	switch args[0] {
	case "get-serialno":
		fmt.Println("device-A")
	case "push":
		write("push-entered", "")
		if mode == "stall-push" {
			time.Sleep(time.Minute)
		}
	case "forward":
		switch args[1] {
		case "tcp:0":
			port := "32100"
			if p, err := os.ReadFile(filepath.Join(dir, "port")); err == nil {
				port = string(p)
			}
			write("mapping", "device-A tcp:"+port+" "+args[2]+"\n")
			if mode == "malformed" {
				fmt.Println("not-a-port")
			} else {
				fmt.Println(port)
			}
		case "--list":
			if mode == "stall-list" {
				time.Sleep(time.Minute)
			}
			p, _ := os.ReadFile(filepath.Join(dir, "mapping"))
			fmt.Print(string(p))
		case "--remove":
			write("remove-entered", args[2])
			if mode == "stall-remove" {
				time.Sleep(time.Minute)
			}
			if mode == "remove-error" {
				os.Exit(7)
			}
			write("removed", args[2])
			write("mapping", "")
		}
	case "shell":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func fakeLifecycle(t *testing.T, mode string) (*Session, string) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(dir, "scrcpy-server-v3.3.4")
	if err = os.WriteFile(jar, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADB", exe)
	s := NewSession(Options{ServerJar: jar, Version: "3.3.4"})
	s.startupTimeout = 20 * time.Second
	s.cleanupTimeout = time.Second
	s.command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		plain := args
		if len(plain) > 1 && plain[0] == "-s" {
			plain = plain[2:]
		}
		if mode == "launch-error" && plain[0] == "shell" {
			return exec.CommandContext(ctx, filepath.Join(dir, "missing-adb"))
		}
		cmd := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestADBHelperProcess$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "ANYKVM_ADB_HELPER="+dir, "ANYKVM_ADB_MODE="+mode, "GORACE=atexit_sleep_ms=0")
		return cmd
	}
	return s, dir
}

func awaitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("helper did not reach", path)
}

func TestStopCancelsStalledStartupWithoutHoldingStateLock(t *testing.T) {
	s, dir := fakeLifecycle(t, "stall-push")
	started := make(chan error, 1)
	go func() { started <- s.Start(0, 0) }()
	awaitFile(t, filepath.Join(dir, "push-entered"))
	state := make(chan bool, 1)
	go func() { state <- s.Running() }()
	select {
	case running := <-state:
		if running {
			t.Fatal("premature running state")
		}
	case <-time.After(time.Second):
		t.Fatal("startup holds state lock")
	}
	stopped := make(chan struct{})
	go func() { s.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(6 * time.Second):
		t.Fatal("Stop did not cancel push")
	}
	if err := <-started; err == nil {
		t.Fatal("cancelled start succeeded")
	}
	s.Stop()
}

func TestPartialStartupReclaimsExactForward(t *testing.T) {
	for _, mode := range []string{"malformed", "launch-error"} {
		t.Run(mode, func(t *testing.T) {
			s, dir := fakeLifecycle(t, mode)
			if err := s.Start(0, 0); err == nil {
				t.Fatal("failed startup succeeded")
			}
			got, err := os.ReadFile(filepath.Join(dir, "removed"))
			if err != nil || string(got) != "tcp:32100" {
				t.Fatalf("forward leaked: %q %v", got, err)
			}
			s.Stop()
			s.Stop()
		})
	}
}

func TestForwardRetirementPreservesOtherOwners(t *testing.T) {
	for _, mapping := range []string{"device-B tcp:32100 localabstract:scrcpy_1234", "device-A tcp:32100 localabstract:scrcpy_other", "device-A tcp:32101 localabstract:scrcpy_1234"} {
		t.Run(mapping, func(t *testing.T) {
			s, dir := fakeLifecycle(t, "")
			s.opts.Serial = "device-A"
			s.scid = "1234"
			s.port = 32100
			if err := os.WriteFile(filepath.Join(dir, "mapping"), []byte(mapping), 0600); err != nil {
				t.Fatal(err)
			}
			if err := s.cleanup(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "remove-entered")); !os.IsNotExist(err) {
				t.Fatal("unrelated mapping removed")
			}
		})
	}
}

func TestCleanupClosesSocketsAndBoundsExternalCommands(t *testing.T) {
	for _, mode := range []string{"stall-remove", "stall-list", "remove-error"} {
		t.Run(mode, func(t *testing.T) {
			s, dir := fakeLifecycle(t, mode)
			s.opts.Serial = "device-A"
			s.scid = "1234"
			s.port = 32100
			os.WriteFile(filepath.Join(dir, "mapping"), []byte("device-A tcp:32100 localabstract:scrcpy_1234"), 0600)
			local, peer := net.Pipe()
			defer peer.Close()
			s.video = local
			done := make(chan error, 1)
			go func() { done <- s.cleanup() }()
			peer.SetReadDeadline(time.Now().Add(time.Second))
			var b [1]byte
			if _, err := peer.Read(b[:]); err == nil {
				t.Fatal("socket not closed")
			} else if e, ok := err.(net.Error); ok && e.Timeout() {
				t.Fatal("socket closure waited for adb")
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cleanup error discarded")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cleanup unbounded")
			}
		})
	}
}

func TestServerChildIsReaped(t *testing.T) {
	s, _ := fakeLifecycle(t, "")
	cmd := s.commandFor(context.Background(), "shell")
	done, err := startLoggedCommand(cmd, "fake-server")
	if err != nil {
		t.Fatal(err)
	}
	s.server, s.serverDone = cmd, done
	if err = s.cleanup(); err != nil {
		t.Fatal(err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("child was not reaped")
	}
}

func TestStartupDeadlineAndRepeatedStop(t *testing.T) {
	s, _ := fakeLifecycle(t, "stall-push")
	s.startupTimeout = time.Second
	started := time.Now()
	if err := s.Start(0, 0); err == nil {
		t.Fatal("stalled push succeeded")
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("startup deadline was not enforced")
	}
	done := make(chan struct{}, 4)
	for i := 0; i < cap(done); i++ {
		go func() { s.Stop(); done <- struct{}{} }()
	}
	for i := 0; i < cap(done); i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("repeated Stop blocked")
		}
	}
}

func TestStartCannotOvertakePendingStop(t *testing.T) {
	s, dir := fakeLifecycle(t, "stall-push")
	first := make(chan error, 1)
	go func() { first <- s.Start(0, 0) }()
	awaitFile(t, filepath.Join(dir, "push-entered"))
	// Hold the lifecycle gate once the first Start has been cancelled, then
	// simulate a pending stop at that boundary. No external startup may begin.
	s.mu.Lock()
	s.stopping++
	s.startCancel()
	s.mu.Unlock()
	if err := <-first; err == nil {
		t.Fatal("cancelled startup succeeded")
	}
	if err := s.Start(0, 0); err == nil {
		t.Fatal("Start overtook retirement")
	}
	s.mu.Lock()
	s.stopping--
	s.mu.Unlock()
	s.Stop()
}

func TestSuccessfulStartKeepsSocketsUntilStop(t *testing.T) {
	s, dir := fakeLifecycle(t, "")
	s.cleanupTimeout = 3 * time.Second
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(filepath.Join(dir, "port"), []byte(port), 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- func() error {
			video, err := listener.Accept()
			if err != nil {
				return err
			}
			defer video.Close()
			video.SetDeadline(time.Now().Add(10 * time.Second))
			if _, err = video.Write([]byte{0}); err != nil {
				return err
			}
			control, err := listener.Accept()
			if err != nil {
				return err
			}
			defer control.Close()
			header := make([]byte, 12)
			binary.BigEndian.PutUint32(header, codecIDH264)
			binary.BigEndian.PutUint32(header[4:], 64)
			binary.BigEndian.PutUint32(header[8:], 48)
			if _, err = video.Write(header); err != nil {
				return err
			}
			packet := make([]byte, 13)
			packet[11] = 1
			packet[12] = 0x65
			if _, err = video.Write(packet); err != nil {
				return err
			}
			var b [1]byte
			_, err = video.Read(b[:])
			if err != io.EOF {
				return fmt.Errorf("socket did not close on Stop: %v", err)
			}
			return nil
		}()
	}()
	defer s.Stop()
	if err = s.Start(0, 30); err != nil {
		t.Fatal(err)
	}
	if !s.Running() {
		t.Fatal("successful start not published")
	}
	data, _, err := s.ReadPacket()
	if err != nil || len(data) != 1 || data[0] != 0x65 {
		t.Fatalf("startup cancellation closed live socket: %x %v", data, err)
	}
	video := s.video
	if err = s.Start(0, 30); err != nil || s.video != video {
		t.Fatal("Start is not idempotent", err)
	}
	s.Stop()
	if err = <-result; err != nil {
		t.Fatal(err)
	}
	if s.Running() {
		t.Fatal("stopped session remains running")
	}
	removed, err := os.ReadFile(filepath.Join(dir, "removed"))
	if err != nil || string(removed) != "tcp:"+port {
		t.Fatalf("forward not reclaimed: %q %v", removed, err)
	}
}

package mobilebridge

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// deadResolver is a loopback UDP socket that never answers.
func deadResolver(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn.LocalAddr().String()
}

func fastTimeouts() map[string]any {
	return map[string]any{
		"MTU_TEST_RETRIES_RESOLVERS": 1,
		"MTU_TEST_TIMEOUT_RESOLVERS": 0.2,
	}
}

func waitStatus(t *testing.T, e *Engine, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for e.Status() != want {
		if time.Now().After(deadline) {
			t.Fatalf("status %q, want %q (last error: %s)", e.Status(), want, e.LastError())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStopWhenIdle(t *testing.T) {
	e := NewEngine()
	for range 2 {
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
	}
	if e.Status() != StatusIdle || e.LocalSOCKSPort() != 0 {
		t.Fatal("not idle")
	}
}

func TestStartRejectsBadInput(t *testing.T) {
	for name, args := range map[string][3]string{
		"profile":   {"stormdns://x", "192.0.2.1", t.TempDir()},
		"resolvers": {validURI(), "nonsense", t.TempDir()},
		"data dir":  {validURI(), "192.0.2.1", " "},
	} {
		e := NewEngine()
		if err := e.Start(args[0], args[1], args[2]); err == nil {
			t.Fatalf("%s: started", name)
		}
		if e.Status() != StatusError || e.LastError() == "" {
			t.Fatalf("%s: status %q", name, e.Status())
		}
		if err := e.Stop(); err != nil || e.Status() != StatusIdle {
			t.Fatalf("%s: stop did not reset", name)
		}
	}
}

func TestStartStopRepeatedAndNoSecretsOnDisk(t *testing.T) {
	dir := t.TempDir()
	e := NewEngine()
	e.overrides = fastTimeouts()
	resolver := deadResolver(t)

	for i := range 3 {
		if err := e.Start(validURI(), resolver, dir); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if err := e.Start(validURI(), resolver, dir); err == nil {
			t.Fatal("second Start succeeded")
		}
		waitStatus(t, e, StatusScanning, 2*time.Second)
		if e.Status() == StatusConnected {
			t.Fatal("connected without a server")
		}
		if _, err := e.TestTCPThroughSOCKS("example.test", 80, 1000); err == nil {
			t.Fatal("probe succeeded while not connected")
		}
		if err := e.Stop(); err != nil {
			t.Fatalf("stop %d: %v", i, err)
		}
		if e.Status() != StatusIdle {
			t.Fatalf("status %q", e.Status())
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != resolversFileName {
			t.Errorf("unexpected file left in data dir: %s", entry.Name())
		}
	}
	info, err := os.Stat(filepath.Join(dir, resolversFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("resolver file mode: %v %v", info, err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	e := NewEngine()
	e.overrides = fastTimeouts()
	resolver, dir := deadResolver(t), t.TempDir()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.Start(validURI(), resolver, dir)
			_, _, _ = e.Status(), e.LastError(), e.LocalSOCKSPort()
			_ = e.Stop()
		}()
	}
	wg.Wait()
	if err := e.Stop(); err != nil {
		t.Fatal(err)
	}
}

// fakeProxy accepts one SOCKS5 session and answers CONNECT with replyCode.
// When response is empty it closes without sending application data.
func fakeProxy(t *testing.T, replyCode byte, response string) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		read := func(n int) []byte {
			b := make([]byte, n)
			_, _ = io.ReadFull(conn, b)
			return b
		}
		read(3) // greeting
		conn.Write([]byte{5, 2})
		read(int(read(2)[1])) // user
		read(int(read(1)[0])) // password
		conn.Write([]byte{1, 0})
		read(4)
		read(int(read(1)[0]) + 2) // domain and port
		conn.Write([]byte{5, replyCode, 0, 1, 0, 0, 0, 0, 0, 0})
		if replyCode != 0 {
			return
		}
		_, _ = conn.Read(make([]byte, 1024))
		conn.Write([]byte(response))
	}()
	return listener.Addr().String()
}

func TestProbeSOCKS(t *testing.T) {
	cases := []struct {
		name     string
		code     byte
		response string
		wantOK   bool
	}{
		{"http response", 0, "HTTP/1.1 200 OK\r\n\r\n", true},
		{"connect refused", 5, "", false},
		{"no response bytes", 0, "", false},
	}
	for _, c := range cases {
		result, err := probeSOCKS(fakeProxy(t, c.code, c.response), "u", "p", "example.test", 80, 2*time.Second)
		if (err == nil) != c.wantOK {
			t.Errorf("%s: result %q err %v", c.name, result, err)
		}
		if c.wantOK && !strings.Contains(result, "HTTP/1.1 200 OK") {
			t.Errorf("%s: result %q", c.name, result)
		}
	}
}

func TestProbeSOCKSRejectsBadArguments(t *testing.T) {
	for _, c := range []struct {
		host    string
		port    int
		timeout time.Duration
	}{{"", 80, time.Second}, {"a b", 80, time.Second}, {"example.test", 0, time.Second}, {"example.test", 80, 0}} {
		if _, err := probeSOCKS("127.0.0.1:1", "u", "p", c.host, c.port, c.timeout); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

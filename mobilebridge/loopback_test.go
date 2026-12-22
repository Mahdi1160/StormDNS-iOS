package mobilebridge

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"stormdns-go/internal/config"
	"stormdns-go/internal/logger"
	"stormdns-go/internal/security"
	"stormdns-go/internal/udpserver"
)

// TestLoopbackTunnel runs the real StormDNS server and client on 127.0.0.1:
// probe -> SOCKS5 -> DNS tunnel -> server -> TCP echo target. It involves no
// public resolver or network, so it says nothing about real-world reachability.
func TestLoopbackTunnel(t *testing.T) {
	upstream := fakeUpstream(t)

	reserve, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	dnsPort := reserve.LocalAddr().(*net.UDPAddr).Port
	reserve.Close()

	serverConfig := filepath.Join(t.TempDir(), "server_config.toml")
	body := "PROTOCOL_TYPE = \"SOCKS5\"\nUDP_HOST = \"127.0.0.1\"\nUDP_PORT = " + strconv.Itoa(dnsPort) +
		"\nDOMAIN = [\"" + testDomain + "\"]\nDATA_ENCRYPTION_METHOD = 3\nLOG_LEVEL = \"ERROR\"\n" +
		"USE_EXTERNAL_SOCKS5 = true\nFORWARD_IP = \"127.0.0.1\"\nFORWARD_PORT = " + strconv.Itoa(upstream) + "\n"
	if err := os.WriteFile(serverConfig, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadServerConfig(serverConfig)
	if err != nil {
		t.Fatal(err)
	}
	codec, err := security.NewCodec(cfg.DataEncryptionMethod, testKey)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serverDone := make(chan error, 1)
	go func() { serverDone <- udpserver.New(cfg, logger.New("test server", cfg.LogLevel), codec).Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-serverDone:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop")
		}
	}()

	e := NewEngine()
	resolver := "127.0.0.1:" + strconv.Itoa(dnsPort)
	for round := range 2 {
		if err := e.Start(validURI(), resolver, t.TempDir()); err != nil {
			t.Fatal(err)
		}
		waitStatus(t, e, StatusConnected, 60*time.Second)
		if e.LocalSOCKSPort() == 0 {
			t.Fatal("no SOCKS port")
		}
		result, err := e.TestTCPThroughSOCKS("echo.example.test", 80, 30000)
		if err != nil {
			t.Fatalf("round %d probe: %v", round, err)
		}
		t.Log(result)
		if err := e.Stop(); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeUpstream stands in for the internet: the server is set to forward through
// it (the server itself refuses loopback targets). It accepts a SOCKS5 CONNECT
// for any name and then echoes.
func fakeUpstream(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				read := func(n int) []byte {
					b := make([]byte, n)
					_, _ = io.ReadFull(conn, b)
					return b
				}
				read(int(read(2)[1])) // greeting and methods
				conn.Write([]byte{5, 0})
				read(4)                   // request header, domain form
				read(int(read(1)[0]) + 2) // name and port
				conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

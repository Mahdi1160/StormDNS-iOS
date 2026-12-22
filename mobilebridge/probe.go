package mobilebridge

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	maxProbeTimeout = 5 * time.Minute
	probeReadLimit  = 512
)

// TestTCPThroughSOCKS connects to host:port through the local SOCKS5 proxy,
// sends an HTTP HEAD request and waits for at least one response byte. The
// target must answer it: an HTTP server or an echo server.
func (e *Engine) TestTCPThroughSOCKS(host string, port int, timeoutMillis int) (string, error) {
	e.mu.Lock()
	status, socksPort, user, password := e.status, e.port, e.user, e.password
	e.mu.Unlock()

	if status != StatusConnected {
		return "", fmt.Errorf("not connected (status: %s)", status)
	}
	proxy := net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort))
	return probeSOCKS(proxy, user, password, host, port, time.Duration(timeoutMillis)*time.Millisecond)
}

func probeSOCKS(proxy, user, password, host string, port int, timeout time.Duration) (string, error) {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" || len(host) > 255 || strings.ContainsAny(host, " \r\n\t/") {
		return "", errors.New("invalid target host")
	}
	if port < 1 || port > 65535 {
		return "", errors.New("invalid target port")
	}
	if timeout <= 0 || timeout > maxProbeTimeout {
		return "", errors.New("timeout must be between 1 ms and 5 minutes")
	}

	started := time.Now()
	conn, err := net.DialTimeout("tcp", proxy, timeout)
	if err != nil {
		return "", fmt.Errorf("connect to local proxy: %w", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(started.Add(timeout)); err != nil {
		return "", err
	}
	r := bufio.NewReader(conn)

	exchange := func(step string, send []byte, replyLen int) ([]byte, error) {
		if _, err := conn.Write(send); err != nil {
			return nil, fmt.Errorf("%s: %w", step, err)
		}
		reply := make([]byte, replyLen)
		if _, err := io.ReadFull(r, reply); err != nil {
			return nil, fmt.Errorf("%s: %w", step, err)
		}
		return reply, nil
	}

	// RFC 1928 greeting offering only username/password (RFC 1929).
	reply, err := exchange("SOCKS5 greeting", []byte{5, 1, 2}, 2)
	if err != nil {
		return "", err
	}
	if reply[0] != 5 || reply[1] != 2 {
		return "", errors.New("SOCKS5 greeting rejected")
	}
	auth := append([]byte{1, byte(len(user))}, user...)
	auth = append(append(auth, byte(len(password))), password...)
	reply, err = exchange("SOCKS5 authentication", auth, 2)
	if err != nil {
		return "", err
	}
	if reply[1] != 0 {
		return "", errors.New("SOCKS5 authentication rejected")
	}

	request := []byte{5, 1, 0}
	ip := net.ParseIP(host)
	switch {
	case ip.To4() != nil:
		request = append(append(request, 1), ip.To4()...)
	case ip != nil:
		request = append(append(request, 4), ip.To16()...)
	default:
		request = append(append(request, 3, byte(len(host))), host...)
	}
	request = binary.BigEndian.AppendUint16(request, uint16(port))

	reply, err = exchange("SOCKS5 CONNECT", request, 4)
	if err != nil {
		return "", err
	}
	if reply[0] != 5 || reply[1] != 0 {
		return "", fmt.Errorf("SOCKS5 CONNECT failed (reply code %d)", reply[1])
	}
	addressLen := 0
	switch reply[3] {
	case 1:
		addressLen = net.IPv4len
	case 4:
		addressLen = net.IPv6len
	case 3:
		n, err := r.ReadByte()
		if err != nil {
			return "", fmt.Errorf("SOCKS5 CONNECT reply: %w", err)
		}
		addressLen = int(n)
	default:
		return "", errors.New("SOCKS5 CONNECT reply has an unknown address type")
	}
	if _, err := io.CopyN(io.Discard, r, int64(addressLen+2)); err != nil {
		return "", fmt.Errorf("SOCKS5 CONNECT reply: %w", err)
	}

	hostHeader := host
	if strings.Contains(host, ":") {
		hostHeader = "[" + host + "]"
	}
	payload := "HEAD / HTTP/1.1\r\nHost: " + hostHeader + "\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, payload); err != nil {
		return "", fmt.Errorf("send request: %w", err)
	}

	buf := make([]byte, probeReadLimit)
	n, err := r.Read(buf)
	if n == 0 {
		if err == nil {
			err = io.ErrNoProgress
		}
		return "", fmt.Errorf("no response bytes: %w", err)
	}

	result := fmt.Sprintf("OK: received %d bytes in %d ms", n, time.Since(started).Milliseconds())
	if line, _, found := strings.Cut(string(buf[:n]), "\r\n"); found && strings.HasPrefix(line, "HTTP/") && len(line) <= 80 {
		result += " (" + strings.ToValidUTF8(line, "?") + ")"
	}
	return result, nil
}

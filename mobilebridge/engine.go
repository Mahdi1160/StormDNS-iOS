// Package mobilebridge is the gomobile-facing wrapper around the StormDNS
// client. Exported signatures use only types that gomobile can bind.
package mobilebridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"stormdns-go/internal/client"
	"stormdns-go/internal/config"
)

// Values returned by Engine.Status.
const (
	StatusIdle         = "idle"
	StatusStarting     = "starting"
	StatusScanning     = client.StateScanning
	StatusInitializing = client.StateInitializing
	StatusConnected    = client.StateConnected
	StatusStopping     = "stopping"
	StatusError        = "error"
)

const (
	// A session-init attempt is not cancellable and can take about 18 s.
	defaultStopTimeout = 25 * time.Second

	configFileName    = "client_config.toml"
	resolversFileName = "client_resolvers.txt"
)

// Engine runs at most one StormDNS client at a time. All methods are safe for
// concurrent use.
type Engine struct {
	mu        sync.Mutex
	status    string
	lastError string
	port      int
	user      string
	password  string
	cancel    context.CancelFunc
	done      chan struct{} // non-nil while a run goroutine is alive

	stopTimeout time.Duration
	overrides   map[string]any // extra TOML keys, used by tests only
}

// NewEngine returns an idle engine.
func NewEngine() *Engine {
	return &Engine{status: StatusIdle, stopTimeout: defaultStopTimeout}
}

// Start validates the input, boots the client and returns. The connection is
// established in the background; poll Status until it reports "connected".
func (e *Engine) Start(profileURI string, resolverText string, dataDir string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.done != nil {
		return errors.New("engine is already running or still stopping")
	}

	e.status, e.lastError = StatusStarting, ""
	app, err := e.bootstrapLocked(profileURI, resolverText, dataDir)
	if err != nil {
		e.status, e.lastError, e.port = StatusError, err.Error(), 0
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.cancel, e.done = cancel, done

	app.SetStateHook(func(state string, stateErr error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.done != done || e.status == StatusStopping {
			return
		}
		e.status = state
		if stateErr != nil {
			e.lastError = stateErr.Error()
		} else if state == StatusConnected {
			e.lastError = ""
		}
	})

	go e.run(ctx, app, done)
	return nil
}

func (e *Engine) run(ctx context.Context, app *client.Client, done chan struct{}) {
	var err error
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("client panic: %v", recovered)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		e.cancel()
		e.cancel, e.done, e.port = nil, nil, 0
		e.user, e.password = "", ""
		switch {
		case err != nil:
			e.status, e.lastError = StatusError, err.Error()
		default:
			e.status = StatusIdle
		}
		close(done)
	}()
	err = app.Run(ctx)
}

// Stop cancels the client and waits for it to finish. It is safe to call at any
// time. If it times out the engine stays "stopping" until the client exits.
func (e *Engine) Stop() error {
	e.mu.Lock()
	if e.done == nil {
		e.status, e.lastError, e.port = StatusIdle, "", 0
		e.mu.Unlock()
		return nil
	}
	done, timeout := e.done, e.stopTimeout
	e.status = StatusStopping
	e.cancel()
	e.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errors.New("timed out waiting for the client to stop")
	}
}

// Status returns one of the Status constants.
func (e *Engine) Status() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// LastError returns the most recent failure, or "". While scanning or
// initializing the client retries by itself, so this is not necessarily fatal.
func (e *Engine) LastError() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastError
}

// LocalSOCKSPort returns the loopback SOCKS5 port of a running engine, else 0.
// The port is only listening while Status is "connected".
func (e *Engine) LocalSOCKSPort() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.port
}

func (e *Engine) bootstrapLocked(profileURI, resolverText, dataDir string) (*client.Client, error) {
	prof, err := parseProfile(profileURI)
	if err != nil {
		return nil, err
	}
	resolvers, err := config.ParseClientResolversText(resolverText)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}

	port, err := freeLoopbackPort()
	if err != nil {
		return nil, fmt.Errorf("find a free local port: %w", err)
	}
	// Other apps on a phone can reach loopback, so the proxy needs a password.
	user, err := randomHex(8)
	if err != nil {
		return nil, err
	}
	password, err := randomHex(24)
	if err != nil {
		return nil, err
	}

	resolversPath := filepath.Join(dataDir, resolversFileName)
	if err := writePrivate(resolversPath, []byte(config.FormatClientResolvers(resolvers))); err != nil {
		return nil, fmt.Errorf("write resolvers: %w", err)
	}

	values := configValues(prof, port, user, password)
	for key, value := range e.overrides {
		values[key] = value
	}
	var encoded bytes.Buffer
	if err := toml.NewEncoder(&encoded).Encode(values); err != nil {
		return nil, errors.New("encode client configuration")
	}

	configPath := filepath.Join(dataDir, configFileName)
	if err := writePrivate(configPath, encoded.Bytes()); err != nil {
		return nil, fmt.Errorf("write configuration: %w", err)
	}
	// The file holds the key and the client only reads it during Bootstrap.
	defer os.Remove(configPath)

	app, err := client.Bootstrap(configPath, config.ClientConfigOverrides{})
	if err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), strings.TrimSpace(prof.EncryptionKey), "<redacted>"))
	}

	e.port, e.user, e.password = port, user, password
	return app, nil
}

// configValues lists only what differs from the client's built-in defaults.
// The concurrency values are a low-resource starting point, not tuned ones.
func configValues(p profile, port int, user, password string) map[string]any {
	return map[string]any{
		"DOMAINS":                []string{p.Domain},
		"DATA_ENCRYPTION_METHOD": p.EncryptionMethod,
		"ENCRYPTION_KEY":         p.EncryptionKey,

		"PROTOCOL_TYPE": "SOCKS5",
		"LISTEN_IP":     "127.0.0.1",
		"LISTEN_PORT":   port,
		"SOCKS5_AUTH":   true,
		"SOCKS5_USER":   user,
		"SOCKS5_PASS":   password,

		"LOCAL_DNS_ENABLED":               false,
		"LOCAL_DNS_CACHE_PERSIST_TO_FILE": false,
		"STARTUP_MODE":                    "resolvers",
		// No log files: they would record resolver addresses.
		"LOG_TO_FILE": false,
		"LOG_LEVEL":   "ERROR",

		"RX_TX_WORKERS":                     1,
		"TUNNEL_PROCESS_WORKERS":            1,
		"MTU_TEST_PARALLELISM_RESOLVERS":    1,
		"RESOLVER_UDP_CONNECTION_POOL_SIZE": 1,
		"TX_CHANNEL_SIZE":                   64,
		"RX_CHANNEL_SIZE":                   64,
	}
}

func freeLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.New("read random bytes")
	}
	return hex.EncodeToString(buf), nil
}

// writePrivate replaces path atomically with a 0600 file.
func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

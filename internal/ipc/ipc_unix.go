//go:build !windows

package ipc

import (
	"fmt"
	"net"
	"os"
	"time"
)

func defaultEndpoint() string {
	return fmt.Sprintf("/tmp/gomux-%d.sock", os.Getuid())
}

func listen(endpoint string) (net.Listener, error) {
	// Probe existing socket: if reachable, another daemon is actively running.
	if conn, err := net.DialTimeout("unix", endpoint, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		return nil, ErrAlreadyRunning
	}

	// Safe to remove stale socket left behind by a crash or SIGKILL.
	if err := os.Remove(endpoint); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("remove stale socket %q: %w", endpoint, err)
	}

	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, fmt.Errorf("listen unix %q: %w", endpoint, err)
	}
	_ = os.Chmod(endpoint, 0600)
	return ln, nil
}

func dial(endpoint string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return net.DialTimeout("unix", endpoint, timeout)
}

func cleanup(endpoint string) {
	_ = os.Remove(endpoint)
}

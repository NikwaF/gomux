//go:build windows

package ipc

import (
	"fmt"
	"net"
	"os/user"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

func defaultEndpoint() string {
	name := "default"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	replacer := strings.NewReplacer(`\`, "_", "/", "_", " ", "_", ":", "_")
	return fmt.Sprintf(`\\.\pipe\gomux-%s`, replacer.Replace(name))
}

func listen(endpoint string) (net.Listener, error) {
	ln, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		InputBufferSize:  64 * 1024,
		OutputBufferSize: 64 * 1024,
	})
	if err != nil {
		return nil, fmt.Errorf("listen pipe %q: %w", endpoint, err)
	}
	return ln, nil
}

func dial(endpoint string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return winio.DialPipe(endpoint, &timeout)
}

func cleanup(endpoint string) {
	// Windows Named Pipes are kernel-managed and cleaned up when handles close.
}

package ipc

import (
	"errors"
	"net"
	"time"
)

// ErrAlreadyRunning indicates an active gomux daemon is already listening on the endpoint.
var ErrAlreadyRunning = errors.New("ipc: server already running")

// DefaultEndpoint returns the platform-native default IPC endpoint for the current user.
func DefaultEndpoint() string {
	return defaultEndpoint()
}

// Listen starts listening on endpoint using Unix Domain Sockets (Linux) or Named Pipes (Windows).
func Listen(endpoint string) (net.Listener, error) {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	return listen(endpoint)
}

// Dial connects to endpoint with the given timeout.
func Dial(endpoint string, timeout time.Duration) (net.Conn, error) {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	return dial(endpoint, timeout)
}

// Cleanup removes any lingering socket artifact on platforms that use filesystem paths.
func Cleanup(endpoint string) {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	cleanup(endpoint)
}

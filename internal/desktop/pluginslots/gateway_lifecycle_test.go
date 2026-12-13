package pluginslots

import (
	"net"
	"strings"
	"testing"
	"time"
)

// A Close that beats the Serve goroutine must still release the loopback port
// immediately without leaving a lingering listening socket.
func TestClosedGatewayStopsAcceptingConnections(t *testing.T) {
	for i := 0; i < 200; i++ {
		g, err := NewGateway("http://127.0.0.1:18080", "sid=fixture-only")
		if err != nil {
			t.Fatalf("gateway %d: %v", i, err)
		}
		address := strings.TrimPrefix(g.browserOrigin, "http://")
		g.Close()
		connection, err := net.DialTimeout("tcp", address, 200*time.Millisecond)
		if err == nil {
			_ = connection.Close()
			t.Fatalf("gateway %d still accepted a connection after Close", i)
		}
	}
}

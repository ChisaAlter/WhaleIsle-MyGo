package sshremote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// ForwardDirection selects a local or reverse SSH tunnel.
type ForwardDirection string

const (
	ForwardLocal   ForwardDirection = "local"
	ForwardReverse ForwardDirection = "reverse"
)

// ForwardSpec is a validated SSH port-forward definition. Local forwards
// listen on the desktop and dial targetHost:targetPort through SSH. Reverse
// forwards ask the remote sshd to listen and dial targetHost:targetPort on the
// desktop when a connection arrives.
type ForwardSpec struct {
	Direction  ForwardDirection `json:"direction"`
	ListenHost string           `json:"listenHost,omitempty"`
	ListenPort int              `json:"listenPort"`
	TargetHost string           `json:"targetHost"`
	TargetPort int              `json:"targetPort"`
}

// ParseForwardSpec accepts the legacy local form
// localPort:remoteHost:remotePort and an explicit local:/reverse: prefix.
// Hosts may be bracketed IPv6 literals when they contain colons.
func ParseForwardSpec(value string) (ForwardSpec, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return ForwardSpec{}, errors.New("forward spec required")
	}
	direction := ForwardLocal
	for _, prefix := range []struct {
		name string
		kind ForwardDirection
	}{
		{"local:", ForwardLocal}, {"reverse:", ForwardReverse},
	} {
		if strings.HasPrefix(strings.ToLower(raw), prefix.name) {
			direction = prefix.kind
			raw = strings.TrimSpace(raw[len(prefix.name):])
			break
		}
	}
	first := strings.IndexByte(raw, ':')
	last := strings.LastIndexByte(raw, ':')
	if first <= 0 || last <= first || last == len(raw)-1 {
		return ForwardSpec{}, errors.New("forward spec must be localPort:remoteHost:remotePort")
	}
	listenPort, err := parseForwardPort(raw[:first])
	if err != nil {
		return ForwardSpec{}, fmt.Errorf("forward listen port: %w", err)
	}
	targetPort, err := parseForwardPort(raw[last+1:])
	if err != nil {
		return ForwardSpec{}, fmt.Errorf("forward target port: %w", err)
	}
	targetHost := strings.TrimSpace(raw[first+1 : last])
	if strings.HasPrefix(targetHost, "[") && strings.HasSuffix(targetHost, "]") {
		targetHost = strings.TrimSuffix(strings.TrimPrefix(targetHost, "["), "]")
	}
	return validateForward(ForwardSpec{Direction: direction, ListenHost: "127.0.0.1", ListenPort: listenPort, TargetHost: targetHost, TargetPort: targetPort})
}

func parseForwardPort(value string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("port out of range")
	}
	return port, nil
}

func validateForward(spec ForwardSpec) (ForwardSpec, error) {
	if spec.Direction != ForwardLocal && spec.Direction != ForwardReverse {
		return ForwardSpec{}, errors.New("unknown forward direction")
	}
	listenHost, _, err := validateLoopbackListenHost(spec.ListenHost)
	if err != nil {
		return ForwardSpec{}, err
	}
	spec.ListenHost = listenHost
	if strings.TrimSpace(spec.TargetHost) == "" {
		return ForwardSpec{}, errors.New("forward target host required")
	}
	if spec.ListenPort < 1 || spec.ListenPort > 65535 || spec.TargetPort < 1 || spec.TargetPort > 65535 {
		return ForwardSpec{}, errors.New("forward port out of range")
	}
	return spec, nil
}

func validateLoopbackListenHost(raw string) (string, net.IP, error) {
	host := strings.TrimSpace(raw)
	if host == "" {
		return "127.0.0.1", net.ParseIP("127.0.0.1"), nil
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if strings.EqualFold(host, "localhost") {
		return "localhost", net.ParseIP("127.0.0.1"), nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", nil, fmt.Errorf("forward listen host %q must be loopback", raw)
	}
	return host, ip, nil
}

// String emits the same compact form accepted by ParseForwardSpec.
func (f ForwardSpec) String() string {
	if f.Direction == ForwardReverse {
		return "reverse:" + strconv.Itoa(f.ListenPort) + ":" + net.JoinHostPort(f.TargetHost, strconv.Itoa(f.TargetPort))
	}
	return strconv.Itoa(f.ListenPort) + ":" + net.JoinHostPort(f.TargetHost, strconv.Itoa(f.TargetPort))
}

// StartForward starts one validated forward on an existing SSH client. The
// returned stop function is idempotent and closes listeners and active
// channels when called.
func StartForward(ctx context.Context, client *ssh.Client, spec ForwardSpec) (func(), error) {
	if client == nil {
		return nil, errors.New("ssh client required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	validated, err := validateForward(spec)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var listener net.Listener
	if validated.Direction == ForwardReverse {
		// x/crypto/ssh exposes remote TCP forwarding through ListenTCP. The
		// listener is consumed by the copy loop below and closes on stop.
		_, listenIP, _ := validateLoopbackListenHost(validated.ListenHost)
		listener, err = client.ListenTCP(&net.TCPAddr{IP: listenIP, Port: validated.ListenPort})
	} else {
		listener, err = net.Listen("tcp", net.JoinHostPort(validated.ListenHost, strconv.Itoa(validated.ListenPort)))
	}
	if err != nil {
		return nil, err
	}
	fwdCtx, cancel := context.WithCancel(ctx)
	var stopOnce sync.Once
	closeForward := func() {
		stopOnce.Do(func() {
			cancel()
			_ = listener.Close()
		})
	}
	unregister := context.AfterFunc(fwdCtx, closeForward)
	stop := func() {
		unregister()
		closeForward()
	}
	if err := ctx.Err(); err != nil {
		stop()
		return nil, err
	}
	if validated.Direction == ForwardReverse {
		go bridgeForwardConnections(fwdCtx, listener, validated.TargetHost, validated.TargetPort)
	} else {
		go bridgeForwardConnections(fwdCtx, listener, validated.TargetHost, validated.TargetPort, client)
	}
	return stop, nil
}

func bridgeForwardConnections(ctx context.Context, listener net.Listener, targetHost string, targetPort int, clients ...*ssh.Client) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func(local net.Conn) {
			defer local.Close()
			stopLocal := context.AfterFunc(ctx, func() { _ = local.Close() })
			defer stopLocal()
			var remote net.Conn
			var dialErr error
			if len(clients) > 0 {
				remote, dialErr = clients[0].DialContext(ctx, "tcp", net.JoinHostPort(targetHost, strconv.Itoa(targetPort)))
			} else {
				remote, dialErr = (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(targetHost, strconv.Itoa(targetPort)))
			}
			if dialErr != nil {
				return
			}
			defer remote.Close()
			stopRemote := context.AfterFunc(ctx, func() { _ = remote.Close() })
			defer stopRemote()
			type closeWriter interface {
				CloseWrite() error
			}
			halfClose := func(c net.Conn) {
				if cw, ok := c.(closeWriter); ok {
					_ = cw.CloseWrite()
				}
			}
			done := make(chan error, 2)
			go func() {
				_, err := io.Copy(remote, local)
				halfClose(remote)
				done <- err
			}()
			go func() {
				_, err := io.Copy(local, remote)
				halfClose(local)
				done <- err
			}()
			for range 2 {
				select {
				case err := <-done:
					if err != nil {
						if ctx.Err() == nil {
							log.Printf("ssh forward %s:%d: %v", targetHost, targetPort, err)
						}
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}(conn)
	}
}

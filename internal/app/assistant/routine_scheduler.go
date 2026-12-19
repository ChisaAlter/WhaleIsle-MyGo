package assistantctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/desktop/bots"
)

// routine_scheduler.go is the native routine loop (control-plane.js tick):
// one lifecycle-owned goroutine, a 10s cadence like the plugin, due-scan →
// watch check → queue through the backend's single run pipeline. Runs
// themselves execute in the Host through the 6b2 wake handoff; settlement
// arrives from the bridge's agent/status forwarding.

const routineTickInterval = 10 * time.Second

// maxWatchChars caps watched content (routine-watch.js MAX_WATCH_CHARS).
const maxWatchChars = 65_536

type routineScheduler struct {
	mu      sync.Mutex
	running bool
	stop    chan struct{}
	done    chan struct{}
}

// startRoutineScheduler launches the tick loop once per backend activation.
func (s *Service) startRoutineScheduler() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.routineSchedulerRunning {
		s.mu.Unlock()
		return
	}
	sched := &routineScheduler{stop: make(chan struct{}), done: make(chan struct{})}
	s.routineScheduler = sched
	s.routineSchedulerRunning = true
	s.mu.Unlock()
	go sched.loop(s)
}

// StopRoutineScheduler halts the loop; part of SuspendAll.
func (s *Service) StopRoutineScheduler() {
	if s == nil {
		return
	}
	s.mu.Lock()
	sched := s.routineScheduler
	s.routineScheduler = nil
	s.routineSchedulerRunning = false
	s.mu.Unlock()
	if sched != nil {
		sched.halt()
	}
}

func (r *routineScheduler) halt() {
	r.mu.Lock()
	if !r.running {
		close(r.stop)
		r.running = true // closed
	}
	r.mu.Unlock()
	<-r.done
}

func (r *routineScheduler) loop(svc *Service) {
	defer close(r.done)
	ticker := time.NewTicker(routineTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			r.tick(svc)
		}
	}
}

// tick mirrors control.tick's due scan (control-plane.js:798-807). Errors are
// isolated per routine: one bad watch never blocks the rest of the scan.
func (r *routineScheduler) tick(svc *Service) {
	backend := svc.NativeBotsBackend()
	if backend == nil {
		return
	}
	service := backend.Service()
	// The service clock is the single time source: tests pin it once and
	// scan, queue and settle all observe the same instant.
	now := service.NowMs()
	for _, id := range service.DueRoutineIDs(now) {
		routine, ok := service.RoutineByID(id)
		if !ok {
			continue
		}
		outcome := bots.WatchOutcome{}
		if routine.Watch != nil {
			outcome = r.runWatch(backend, routine)
		}
		// Occupied/busy skips are decided inside the pipeline exactly like
		// the plugin; the tick does not second-guess them.
		_, _ = backend.RunRoutineNow(id, false, outcome)
	}
}

// runWatch executes one watch check (routine-watch.js): URL over the app's
// proxy-honoring HTTP client, command through the platform shell — the
// plugin's exact semantic (cmd /d /s /c, sh -c), owner-only by design: watch
// configuration is only reachable through the owner routine save path, no
// model tool can set it (index.js:220-222 invariant).
func (r *routineScheduler) runWatch(backend *bots.Backend, routine bots.Routine) bots.WatchOutcome {
	watch := routine.Watch
	checkedAt := time.UnixMilli(backend.Service().NowMs()).UTC().Format(time.RFC3339)
	timeout := time.Duration(watch.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	outcome := bots.WatchOutcome{CheckedAt: checkedAt}
	var content string
	var err error
	if watch.Kind == "url" {
		content, err = fetchURLWatch(watch.Value, timeout)
	} else {
		cwd := watchWorkdir(backend, routine)
		content, err = runCommandWatch(watch.Value, cwd, timeout)
	}
	if err != nil {
		outcome.Error = err.Error() // detail-ok: journaled watch-failure record field, never view state
		return outcome
	}
	sum := sha256.Sum256([]byte(content))
	outcome.Hash = hex.EncodeToString(sum[:])
	outcome.Content = clipWatchContent(content)
	return outcome
}

func clipWatchContent(content string) string {
	if len(content) > maxWatchChars {
		return content[:maxWatchChars]
	}
	return content
}

const maxWatchRedirects = 5

type watchIPResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

func effectiveWatchPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func checkWatchRedirect(initialURL *url.URL, req *http.Request, via []*http.Request) error {
	if len(via) >= maxWatchRedirects {
		return errors.New("watch redirect limit exceeded")
	}
	if req == nil || req.URL == nil {
		return errors.New("watch redirect target is empty")
	}
	nextURL, err := bots.ValidateRoutineWatchURL(req.URL.String())
	if err != nil {
		return err
	}
	var prev *url.URL
	if len(via) > 0 && via[len(via)-1] != nil {
		prev = via[len(via)-1].URL
	}
	if initialURL == nil && len(via) > 0 && via[0] != nil {
		initialURL = via[0].URL
	}
	if prev != nil && strings.EqualFold(prev.Scheme, "https") && !strings.EqualFold(nextURL.Scheme, "https") {
		return errors.New("watch redirect HTTPS downgrade blocked")
	}
	if initialURL != nil && strings.EqualFold(initialURL.Scheme, "https") && !strings.EqualFold(nextURL.Scheme, "https") {
		return errors.New("watch redirect HTTPS downgrade blocked")
	}
	nextHost := bots.NormalizeWatchHost(nextURL.Hostname())
	nextPort := effectiveWatchPort(nextURL)
	if bots.IsLoopbackWatchHost(nextHost) {
		initialHost := ""
		initialPort := ""
		if initialURL != nil {
			initialHost = bots.NormalizeWatchHost(initialURL.Hostname())
			initialPort = effectiveWatchPort(initialURL)
		}
		if !bots.IsLoopbackWatchHost(initialHost) || nextHost != initialHost || nextPort != initialPort {
			return errors.New("watch redirect to loopback target blocked")
		}
	}
	if prev != nil {
		prevHost := bots.NormalizeWatchHost(prev.Hostname())
		prevPort := effectiveWatchPort(prev)
		if prevHost != nextHost || prevPort != nextPort || !strings.EqualFold(prev.Scheme, nextURL.Scheme) {
			req.Header.Del("Authorization")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("Cookie")
		}
	}
	return nil
}

func newWatchHTTPTransport(initialURL *url.URL, timeout time.Duration, resolver watchIPResolver) *http.Transport {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialTimeout := timeout
	if dialTimeout <= 0 || dialTimeout > 10*time.Second {
		dialTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: dialTimeout}
	initialHost := ""
	initialPort := ""
	if initialURL != nil {
		initialHost = bots.NormalizeWatchHost(initialURL.Hostname())
		initialPort = effectiveWatchPort(initialURL)
	}
	initialLoopback := bots.IsLoopbackWatchHost(initialHost)
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if host == "" || strings.Contains(host, "%") {
				return nil, errors.New("watch dial host is not allowed")
			}
			normHost := bots.NormalizeWatchHost(host)
			if bots.IsBlockedInternalWatchHost(normHost) {
				return nil, errors.New("watch dial internal host blocked")
			}
			allowLoopback := initialLoopback && normHost == initialHost && port == initialPort
			ips, err := resolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errors.New("watch dial resolved no IP addresses")
			}
			for _, ip := range ips {
				if allowLoopback {
					if !ip.IsValid() || ip.Zone() != "" || !ip.Unmap().IsLoopback() {
						return nil, errors.New("watch dial blocked non-loopback address")
					}
					continue
				}
				if bots.IsBlockedWatchAddr(ip) {
					return nil, errors.New("watch dial blocked non-public address")
				}
			}
			var lastErr error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
			return nil, lastErr
		},
	}
}

func fetchURLWatch(rawURL string, timeout time.Duration) (string, error) {
	return fetchURLWatchWithResolver(rawURL, timeout, nil)
}

func fetchURLWatchWithResolver(rawURL string, timeout time.Duration, resolver watchIPResolver) (string, error) {
	initialURL, err := bots.ValidateRoutineWatchURL(rawURL)
	if err != nil {
		return "", err
	}
	transport := newWatchHTTPTransport(initialURL, timeout, resolver)
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return checkWatchRedirect(initialURL, req, via)
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, initialURL.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", errWatchStatus(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWatchChars+1))
	if err != nil {
		return "", err
	}
	return clipWatchContent(string(body)), nil
}

type watchStatusError int

func errWatchStatus(code int) error { return watchStatusError(code) }

func (e watchStatusError) Error() string {
	return fmt.Sprintf("Watch URL returned HTTP %d.", int(e))
}

// runCommandWatch mirrors runCommandWatch (routine-watch.js:44-66): platform
// shell without interpolation of our own — cmd /d /s /c on Windows, sh -c
// elsewhere, timeout kill, stdout+stderr concatenated, 64k cap.
func runCommandWatch(command, cwd string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/d", "/s", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	if cwd != "" {
		cmd.Dir = cwd
	}
	// WaitDelay bounds the post-kill pipe drain: on Windows the shell2019s
	// grandchild can hold stdout open after the shell dies, and without it
	// CombinedOutput blocks until the grandchild exits on its own.
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return "", &watchTimeoutError{ms: timeout.Milliseconds()}
	}
	if err != nil {
		return "", err
	}
	return clipWatchContent(string(output)), nil
}

type watchTimeoutError struct{ ms int64 }

func (e *watchTimeoutError) Error() string {
	return fmt.Sprintf("Watch command failed: timed out after %dms", e.ms)
}

// watchWorkdir mirrors watchCwd (control-plane.js:109-116): the bot's
// workspace directory when resolvable, else the DSH home.
func watchWorkdir(backend *bots.Backend, routine bots.Routine) string {
	target, ok := backend.Service().Item(routine.BotID)
	if ok && target.WorkspaceID != "" && backend.ResolveWorkspace != nil {
		if path, resolved := backend.ResolveWorkspace(target.WorkspaceID); resolved && path != "" {
			if stat, err := os.Stat(path); err == nil && stat.IsDir() {
				return path
			}
		}
	}
	if backend.MemoryHome != nil {
		return backend.MemoryHome()
	}
	return ""
}

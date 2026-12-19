package captain

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"whaleisle/internal/desktop/sshremote"
)

// In-process SSH server whose exec handler interprets the shell lines the
// ssh carrier builds and runs them against LOCAL temp directories, emulating
// the remote machine. The carrier only ever builds simple forms — quoted
// argv, `cd X && cmd`, `test -d X`, `printf '%s' "$HOME"` — so a small
// POSIX-word parser covers them faithfully; anything else fails loudly so a
// regression in command construction cannot hide.

type sshTestServer struct {
	t        *testing.T
	listener net.Listener
	home     string // the fake remote $HOME (a local temp dir)
	mu       sync.Mutex
	offline  bool
	execs    []string
	execHook func(argv []string, cwd string) // optional observation hook
}

func newSSHTestServer(t *testing.T) *sshTestServer {
	t.Helper()
	s := &sshTestServer{t: t, home: t.TempDir()}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "test-password" {
				return nil, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.listener = listener
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			down := s.offline
			s.mu.Unlock()
			if down {
				_ = raw.Close()
				continue
			}
			go s.serve(raw, cfg)
		}
	}()
	t.Cleanup(func() { listener.Close() })
	return s
}

func (s *sshTestServer) port() int { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *sshTestServer) setOffline(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offline = down
}

func (s *sshTestServer) commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.execs...)
}

func (s *sshTestServer) serve(raw net.Conn, cfg *ssh.ServerConfig) {
	conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for next := range chans {
		if next.ChannelType() != "session" {
			_ = next.Reject(ssh.Prohibited, "only session channels")
			continue
		}
		ch, chReqs, err := next.Accept()
		if err != nil {
			continue
		}
		go s.serveSession(ch, chReqs)
	}
}

func (s *sshTestServer) serveSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	for req := range reqs {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if ssh.Unmarshal(req.Payload, &payload) != nil {
			_ = req.Reply(false, nil)
			continue
		}
		_ = req.Reply(true, nil)
		s.mu.Lock()
		s.execs = append(s.execs, payload.Command)
		s.mu.Unlock()
		stdout, stderr, code := s.runLine(payload.Command)
		_, _ = ch.Write([]byte(stdout))
		if stderr != "" {
			_, _ = ch.Stderr().Write([]byte(stderr))
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
		_ = ch.Close()
		return
	}
}

// runLine interprets one shell line: &&-chained commands with `cd` builtins,
// test/printf builtins, everything else as a direct subprocess.
func (s *sshTestServer) runLine(line string) (string, string, int) {
	cwd := s.home
	var stdout, stderr strings.Builder
	steps := splitShellChain(line)
	for _, step := range steps {
		words, err := parseShellWords(step)
		if err != nil || len(words) == 0 {
			return stdout.String(), "unparseable shell line: " + step, 2
		}
		for i, w := range words {
			words[i] = strings.ReplaceAll(w, "$HOME", s.home)
		}
		switch words[0] {
		case "cd":
			if len(words) != 2 {
				return stdout.String(), "cd arity", 2
			}
			cwd = words[1]
			continue
		case "test":
			if len(words) == 3 && words[1] == "-d" {
				if info, err := os.Stat(words[2]); err == nil && info.IsDir() {
					continue
				}
				return stdout.String(), "", 1
			}
			return stdout.String(), "unsupported test form", 2
		case "printf":
			// Only the home-probe form is ever built.
			if len(words) == 3 && words[1] == "%s" {
				stdout.WriteString(words[2])
				continue
			}
			return stdout.String(), "unsupported printf form", 2
		}
		var extraEnv []string
		if words[0] == "env" {
			i := 1
			for i < len(words) && strings.Contains(words[i], "=") {
				extraEnv = append(extraEnv, words[i])
				i++
			}
			if i >= len(words) {
				return stdout.String(), "env missing command", 2
			}
			words = words[i:]
		}
		if cwd != "" {
			if rel, err := filepath.Rel(s.home[:3], cwd); err == nil && strings.HasPrefix(rel, "..") {
				_ = rel // cwd may live anywhere; the emulator is permissive
			}
		}
		cmd := exec.Command(words[0], words[1:]...)
		if len(extraEnv) > 0 {
			cmd.Env = mergeTestEnv(os.Environ(), extraEnv)
		}
		if cwd != "" {
			if info, err := os.Stat(cwd); err == nil && info.IsDir() {
				cmd.Dir = cwd
			}
		}
		if s.execHook != nil {
			s.execHook(words, cwd)
		}
		var outBuf, errBuf strings.Builder
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		runErr := cmd.Run()
		stdout.WriteString(outBuf.String())
		stderr.WriteString(errBuf.String())
		if runErr != nil {
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				return stdout.String(), stderr.String(), exitErr.ExitCode()
			}
			return stdout.String(), stderr.String() + runErr.Error(), 127
		}
	}
	return stdout.String(), stderr.String(), 0
}

// splitShellChain splits on top-level && outside single quotes.
func splitShellChain(line string) []string {
	out := []string{}
	var current strings.Builder
	inQuote := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch == '\'' {
			inQuote = !inQuote
			current.WriteByte(ch)
			continue
		}
		if !inQuote && ch == '&' && i+1 < len(line) && line[i+1] == '&' {
			out = append(out, strings.TrimSpace(current.String()))
			current.Reset()
			i++
			continue
		}
		current.WriteByte(ch)
	}
	if strings.TrimSpace(current.String()) != "" {
		out = append(out, strings.TrimSpace(current.String()))
	}
	return out
}

// parseShellWords parses POSIX shell words with single-quote semantics: the
// only quoting the carrier emits. Adjacent quoted/unquoted fragments concat
// ('a'\”b' form included).
func parseShellWords(s string) ([]string, error) {
	words := []string{}
	var current strings.Builder
	inWord := false
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' {
			if inWord {
				words = append(words, current.String())
				current.Reset()
				inWord = false
			}
			i++
			continue
		}
		if ch == '"' {
			// Double quotes group like single quotes for the carrier's
			// commands; the only expansion ($HOME) is applied afterwards.
			inWord = true
			end := strings.IndexByte(s[i+1:], '"')
			if end < 0 {
				return nil, fmt.Errorf("unterminated double quote")
			}
			current.WriteString(s[i+1 : i+1+end])
			i += end + 2
			continue
		}
		if ch == '\'' {
			inWord = true
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("unterminated quote")
			}
			current.WriteString(s[i+1 : i+1+end])
			i += end + 2
			// shq escapes embedded quotes as '\'' — the closing quote
			// immediately followed by \' reopens. Handle by looping: the
			// backslash-quote sequence after a close starts a literal '.
			for i+3 <= len(s) && strings.HasPrefix(s[i:], `\'\'`) {
				current.WriteByte('\'')
				i += 4
				end = strings.IndexByte(s[i:], '\'')
				if end < 0 {
					return nil, fmt.Errorf("unterminated quote after escape")
				}
				current.WriteString(s[i : i+end])
				i += end + 1
			}
			continue
		}
		if ch == '\\' && i+1 < len(s) {
			inWord = true
			current.WriteByte(s[i+1])
			i += 2
			continue
		}
		inWord = true
		current.WriteByte(ch)
		i++
	}
	if inWord {
		words = append(words, current.String())
	}
	return words, nil
}

// sshTestMachine describes the fake remote as a journaled machine.
func (s *sshTestServer) machine(remoteRepo string) SSHMachine {
	return SSHMachine{Host: "127.0.0.1", Port: s.port(), Username: "mirror", RemoteRepo: remoteRepo}
}

// executor dials the test server with the shared client path — exactly what
// the production connector does once the registry resolves.
func (s *sshTestServer) executor(t *testing.T) SSHExecutor {
	t.Helper()
	ex, err := DialSSHExecutor(context.Background(), sshTestTunnelConfig(s), sshTestDialOptions())
	if err != nil {
		t.Fatal(err)
	}
	return ex
}

func sshTestTunnelConfig(s *sshTestServer) sshremote.TunnelConfig {
	return sshremote.TunnelConfig{Host: "127.0.0.1", Port: s.port(), User: "mirror", Password: "test-password"}
}

// scannedLines is a helper reading lines for meta assertions.
func scannedLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := []string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func sshTestDialOptions() sshremote.DialOptions {
	return sshremote.DialOptions{TrustOnFirstUse: true, HostKeyMode: sshremote.HostKeyOff}
}

// mergeTestEnv applies KEY=VAL overrides on top of base, replacing any
// existing entries with the same key (case-insensitively on Windows-style
// keys or exact match on POSIX) so cleared variables like GIT_SSH= take effect.
func mergeTestEnv(base, overrides []string) []string {
	overrideKeys := make(map[string]struct{}, len(overrides))
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[strings.ToUpper(k)] = struct{}{}
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, replaced := overrideKeys[strings.ToUpper(k)]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	out = append(out, overrides...)
	return out
}

package captain

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/desktop/sshremote"
)

// End-to-end ssh carrier tests. The in-process SSH server emulates the
// remote machine by interpreting the carrier's shell lines and running them
// against local temp git repos, so the same code paths — quoting, mirror
// meta, worktree ops, CAS merge, parking — execute exactly as in production.

// testSSHConnector dials the in-process server regardless of the machine's
// registry entry, so lifecycle tests never touch real credentials.
type testSSHConnector struct {
	server *sshTestServer
	mu     sync.Mutex
	dialed int
}

func (c *testSSHConnector) executor(ctx context.Context, _ SSHMachine) (SSHExecutor, error) {
	c.mu.Lock()
	c.dialed++
	c.mu.Unlock()
	return DialSSHExecutor(ctx, sshTestTunnelConfig(c.server), sshTestDialOptions())
}

func (c *testSSHConnector) dials() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dialed
}

type sshFixture struct {
	svc        *Service
	fake       *fakeWorkerHost
	runner     *WorkRunner
	server     *sshTestServer
	connector  *testSSHConnector
	remoteRepo string // local git repo playing the remote machine's repo
	mirrorCwd  string // local mirror dir of remoteRepo the bot submits as cwd
	mirrorDir  string
	dshHome    string
	userData   string
	remoteRoot string
	mu         sync.Mutex
	notify     []error
}

func newSSHFixture(t *testing.T) *sshFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("ssh lifecycle test")
	}
	server := newSSHTestServer(t)
	remoteRepo := initTestRepo(t)
	dshHome := t.TempDir()
	userData := t.TempDir()
	remoteRoot := filepath.Join(dshHome, "remote-workspaces")

	// The machine registry entry matching the test server.
	machines := map[string]any{
		"list": []map[string]any{{
			"id": "test-machine", "name": "Test Machine",
			"host": "127.0.0.1", "port": server.port(),
			"username": "mirror", "password": "test-password",
		}},
	}
	writeJSONFile(t, filepath.Join(remoteRoot, "machines.json"), machines)

	// The user mirror binding the repo, in dsh-remote's layout.
	tag := sshremote.MirrorTag("127.0.0.1", "mirror", server.port())
	mirrorDir := filepath.Join(remoteRoot, tag, filepath.Base(remoteRepo))
	if err := os.MkdirAll(mirrorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(mirrorDir, ".dsh-remote-meta.json"), map[string]any{
		"host": "127.0.0.1", "port": server.port(),
		"username": "mirror", "remotePath": remoteRepo,
	})

	svc, err := Open(userData)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeWorkerHost(t)
	connector := &testSSHConnector{server: server}
	fx := &sshFixture{
		svc: svc, fake: fake, server: server, connector: connector,
		remoteRepo: remoteRepo, mirrorCwd: mirrorDir, mirrorDir: mirrorDir,
		dshHome: dshHome, userData: userData, remoteRoot: remoteRoot,
	}
	runner := NewWorkRunner(context.Background(), svc, WorkerHost{Client: fake.client()}, userData, nil, dshHome, func(err error) {
		fx.mu.Lock()
		fx.notify = append(fx.notify, err)
		fx.mu.Unlock()
	})
	runner.sshDialer = connector
	svc.SetSSHMirrorRoot(filepath.Join(dshHome, "remote-workspaces"))
	svc.SetSSHExecFactory(func(ctx context.Context, _ SSHMachine) (SSHExecutor, error) {
		return DialSSHExecutor(ctx, sshTestTunnelConfig(server), sshTestDialOptions())
	})
	t.Cleanup(runner.Close)
	fx.runner = runner

	// Bind resolution to the test registry instead of the real DSH home.
	previous := ResolveSSHBinding
	ResolveSSHBinding = func(cwd string) (*SSHMachine, error) {
		return ResolveSSHBindingIn(cwd, remoteRoot)
	}
	t.Cleanup(func() { ResolveSSHBinding = previous })
	return fx
}

func writeJSONFile(t *testing.T, path string, doc any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (fx *sshFixture) waitState(t *testing.T, dispatchID, want string) *Execution {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		x, err := fx.svc.GetWork(dispatchID)
		if err == nil && x.State == want {
			return x
		}
		time.Sleep(20 * time.Millisecond)
	}
	x, _ := fx.svc.GetWork(dispatchID)
	fx.mu.Lock()
	notify := append([]error(nil), fx.notify...)
	fx.mu.Unlock()
	t.Fatalf("execution never reached %s: %+v; notify=%v", want, x, notify)
	return nil
}

func (fx *sshFixture) sshSpec() Spec {
	return Spec{
		Title: "Remote fix", Prompt: "do it", Cwd: fx.mirrorCwd,
		Into: IntoNewWorktree, Carrier: CarrierSSH,
	}
}

// --- submit validation ---

func TestSSHSubmitValidation(t *testing.T) {
	fx := newSSHFixture(t)

	// same-folder is refused for the ssh carrier.
	spec := fx.sshSpec()
	spec.Into = IntoSameFolder
	if _, err := fx.svc.SubmitWork(spec, "", "", "bot-a"); err == nil ||
		!strings.Contains(err.Error(), "same-folder") {
		t.Fatalf("same-folder must be refused for ssh: %v", err)
	}

	// A cwd outside any mirror is refused.
	spec = fx.sshSpec()
	spec.Cwd = fx.remoteRepo
	if _, err := fx.svc.SubmitWork(spec, "", "", "bot-a"); err == nil {
		t.Fatal("unresolvable mirror cwd must be refused at submit")
	}

	// A valid mirror cwd is accepted with the machine facts journaled.
	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if x.SSH == nil {
		t.Fatal("ssh machine facts not journaled")
	}
	if x.SSH.Host != "127.0.0.1" || x.SSH.Username != "mirror" || x.SSH.Port != fx.server.port() {
		t.Fatalf("ssh facts: %+v", x.SSH)
	}
	if x.SSH.RemoteRepo != fx.remoteRepo {
		t.Fatalf("remote repo: %q want %q", x.SSH.RemoteRepo, fx.remoteRepo)
	}
	// Stop it so the lifecycle does not race the rest of the test.
	if _, _, err := fx.svc.StopWork(x.DispatchID); err != nil {
		t.Fatal(err)
	}
}

// --- full lifecycle ---

func TestSSHRunnerLifecycleEndToEnd(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "remote worker summary")

	item, err := fx.svc.Apply(Command{
		Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("ssh tracked item"),
	}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}

	x, err := fx.svc.SubmitWork(fx.sshSpec(), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("receipt: %+v", settled.Receipt)
	}

	// The remote worktree exists under the machine home's app-owned root.
	wantWT := filepath.Join(fx.server.home, ".whaleisle-captain", "worktrees", x.DispatchID)
	if info, err := os.Stat(wantWT); err != nil || !info.IsDir() {
		t.Fatalf("remote worktree missing at %q: %v", wantWT, err)
	}
	if settled.RemoteWT == "" || settled.RemoteHome == "" {
		t.Fatalf("remote facts not journaled: %+v", settled)
	}

	// The worker session was created with the captain mirror as its cwd, and
	// the mirror carries dsh-remote's exact meta format.
	if fx.fake.createdCwd == "" || !strings.Contains(filepath.ToSlash(fx.fake.createdCwd), "captain-") {
		t.Fatalf("worker session cwd is not the captain mirror: %q", fx.fake.createdCwd)
	}
	metaPath := filepath.Join(fx.fake.createdCwd, ".dsh-remote-meta.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("captain mirror meta missing: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"host", "port", "username", "remotePath"} {
		if _, ok := meta[key]; !ok {
			t.Fatalf("mirror meta missing %q: %v", key, meta)
		}
	}
	if meta["remotePath"] != settled.RemoteWT {
		t.Fatalf("mirror remotePath %v does not point at the remote worktree %q", meta["remotePath"], settled.RemoteWT)
	}
	if meta["username"] != "mirror" || meta["host"] != "127.0.0.1" {
		t.Fatalf("mirror identity: %v", meta)
	}

	// The prompt instructs the rw_* tools against the remote worktree.
	if !strings.Contains(fx.fake.lastPrompt(), "rw_") {
		t.Fatalf("ssh worker prompt must mention rw_* tools: %q", fx.fake.lastPrompt())
	}

	// The item outcome landed atomically with the settle.
	view, err := fx.svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	foundComment := false
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			if text, ok := ev.Data["text"].(string); ok && strings.Contains(text, "Worker 已完成执行") {
				foundComment = true
			}
		}
	}
	if !foundComment {
		t.Fatalf("outcome comment missing: %+v", view.Events)
	}
}

func TestSSHQuotingPathsWithSpacesAndQuotes(t *testing.T) {
	fx := newSSHFixture(t)
	// Move the "remote" repo into a directory whose name exercises the POSIX
	// quoting: spaces and a single quote.
	parent := filepath.Join(fx.server.home, "weird 'quoted' dir")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(parent, "repo space")
	if err := os.Rename(fx.remoteRepo, moved); err != nil {
		t.Fatal(err)
	}
	fx.remoteRepo = moved
	writeJSONFile(t, filepath.Join(fx.mirrorDir, ".dsh-remote-meta.json"), map[string]any{
		"host": "127.0.0.1", "port": fx.server.port(),
		"username": "mirror", "remotePath": moved,
	})
	fx.fake.streamEvents = turnEvents("x", "done")

	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("receipt: %+v", settled.Receipt)
	}
}

// --- verify over ssh ---

func TestSSHVerifyOverSSH(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	// A failing verify command maps to a failed execution with the tail.
	spec := fx.sshSpec()
	spec.VerifyArgv = []string{"go", "build", "./..."}
	x, err := fx.svc.SubmitWork(spec, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkFailed)
	if settled.Receipt == nil {
		t.Fatal("receipt missing")
	}
	if settled.Receipt.VerifyStatus != "failed" {
		t.Fatalf("verify status: %q", settled.Receipt.VerifyStatus)
	}
	if settled.Receipt.ExitCode == 0 {
		t.Fatal("failing verify must surface a non-zero exit code")
	}
}

// --- owner actions over ssh ---

func TestSSHOwnerInspectMergeDiscard(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)

	// Inspect: repo/worktree paths, branch, CAS oids all populated.
	inspection, err := fx.svc.InspectWork(context.Background(), settled.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.RepoRoot != fx.remoteRepo {
		t.Fatalf("inspect repo: %q want %q", inspection.RepoRoot, fx.remoteRepo)
	}
	if inspection.WorktreePath == "" || inspection.TargetOid == "" || inspection.CandidateOid == "" || inspection.TreeOid == "" {
		t.Fatalf("inspection incomplete: %+v", inspection)
	}
	if !inspection.RepoClean {
		t.Fatalf("fresh repo must inspect clean: %+v", inspection)
	}

	// CAS with a wrong oid is refused as work_changed.
	if _, err := fx.svc.MergeWork(context.Background(), settled.DispatchID, "0000000000000000000000000000000000000000", inspection.TreeOid); err == nil {
		t.Fatal("stale target oid must be refused")
	} else if coded, ok := err.(*Error); !ok || coded.Code != ErrCodeWorkChanged {
		t.Fatalf("stale target oid must be work_changed: %v", err)
	}

	// Dirty remote repo checkout refuses the merge.
	dirty := filepath.Join(fx.remoteRepo, "dirty.txt")
	if err := os.WriteFile(dirty, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirtyInspection, err := fx.svc.InspectWork(context.Background(), settled.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if dirtyInspection.RepoClean {
		t.Fatal("dirty repo must inspect dirty")
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}

	// Happy-path merge: no-ff commit lands on the remote repo's branch, the
	// remote worktree and branch are reclaimed, the captain mirror removed.
	mirrorDir := fx.fake.createdCwd
	outcome, err := fx.svc.MergeWork(context.Background(), settled.DispatchID, inspection.TargetOid, inspection.TreeOid)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.CommitOid == "" {
		t.Fatalf("merge outcome: %+v", outcome)
	}
	wtLocal := filepath.Join(fx.server.home, ".whaleisle-captain", "worktrees", settled.DispatchID)
	if _, err := os.Stat(wtLocal); !os.IsNotExist(err) {
		t.Fatalf("remote worktree must be reclaimed: stat err %v", err)
	}
	if _, err := os.Stat(mirrorDir); !os.IsNotExist(err) {
		t.Fatalf("captain mirror must be removed on merge: stat err %v", err)
	}

	// A repeated merge is a no-op replay (idempotent per Wisle), never a
	// double merge.
	again, err := fx.svc.MergeWork(context.Background(), settled.DispatchID, inspection.TargetOid, inspection.TreeOid)
	if err != nil {
		t.Fatal(err)
	}
	if !again.AlreadyMerged {
		t.Fatalf("repeated merge must be a no-op replay: %+v", again)
	}
}

func TestSSHMergeConflictAborts(t *testing.T) {
	fx := newSSHFixture(t)
	// The worker's change conflicts with a later commit on main.
	fx.fake.streamEvents = turnEvents("x", "done")
	fx.fake.onPrompt = func() {
		// Emulate the worker editing file.txt in the remote worktree: the
		// single dispatch dir under the app-owned root is this execution's.
		root := filepath.Join(fx.server.home, ".whaleisle-captain", "worktrees")
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 1 {
			return
		}
		wt := filepath.Join(root, entries[0].Name())
		data := []byte("worker change\n")
		if err := os.WriteFile(filepath.Join(wt, "file.txt"), data, 0o644); err != nil {
			return
		}
		gitIn(t, wt, "add", ".")
		gitIn(t, wt, "commit", "-m", "worker change")
	}

	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)

	// Move main with a conflicting change to the same file.
	if err := os.WriteFile(filepath.Join(fx.remoteRepo, "file.txt"), []byte("owner change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, fx.remoteRepo, "add", ".")
	gitIn(t, fx.remoteRepo, "commit", "-m", "conflicting owner change")

	inspection, err := fx.svc.InspectWork(context.Background(), settled.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	beforeHead := strings.TrimSpace(gitOut(t, fx.remoteRepo, "rev-parse", "HEAD"))
	_, err = fx.svc.MergeWork(context.Background(), settled.DispatchID, inspection.TargetOid, inspection.TreeOid)
	if err == nil {
		t.Fatal("conflict must be refused")
	} else if coded, ok := err.(*Error); !ok || coded.Code != ErrCodePublishConflict {
		t.Fatalf("conflict must surface publish_conflict: %v", err)
	}
	afterHead := strings.TrimSpace(gitOut(t, fx.remoteRepo, "rev-parse", "HEAD"))
	if beforeHead != afterHead {
		t.Fatal("conflicted merge must abort and leave the repo unchanged")
	}
}

func TestSSHDiscardReclaims(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	mirrorDir := fx.fake.createdCwd

	if err := fx.svc.DiscardWork(context.Background(), fx.userData, settled.DispatchID); err != nil {
		t.Fatal(err)
	}
	wtLocal := filepath.Join(fx.server.home, ".whaleisle-captain", "worktrees", settled.DispatchID)
	if _, err := os.Stat(wtLocal); !os.IsNotExist(err) {
		t.Fatalf("discard must remove the remote worktree: %v", err)
	}
	if _, err := os.Stat(mirrorDir); !os.IsNotExist(err) {
		t.Fatalf("discard must remove the captain mirror: %v", err)
	}
	after, err := fx.svc.GetWork(settled.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Discarded {
		t.Fatal("execution must be marked discarded")
	}
}

// --- parking ---

func TestSSHParkingResumeAfterOffline(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	// Probe quickly in tests instead of the production backoff.
	prevMin, prevMax := parkProbeMin, parkProbeMax
	parkProbeMin, parkProbeMax = 60*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { parkProbeMin, parkProbeMax = prevMin, prevMax })

	// The machine starts unreachable: the execution parks instead of failing.
	fx.server.setOffline(true)
	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	parked := fx.waitState(t, x.DispatchID, WorkParked)
	if parked.ParkedReason == "" || parked.ParkedDeadline == 0 {
		t.Fatalf("parked row incomplete: %+v", parked)
	}
	if parked.ParkedStep == "" {
		t.Fatal("parked step missing")
	}

	// Reachable again: the reaper resumes the lifecycle without resending —
	// the worker session rule from 3a holds — and the execution settles.
	fx.server.setOffline(false)
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("receipt: %+v", settled.Receipt)
	}
	if fx.fake.prompts != 1 {
		t.Fatalf("exactly one prompt must ever be sent, got %d", fx.fake.prompts)
	}
}

func TestSSHParkDeadlineExpiresAtomically(t *testing.T) {
	fx := newSSHFixture(t)

	prevDeadline := ParkDeadlineMs
	ParkDeadlineMs = 300
	t.Cleanup(func() { ParkDeadlineMs = prevDeadline })
	prevMin, prevMax := parkProbeMin, parkProbeMax
	parkProbeMin, parkProbeMax = 50*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { parkProbeMin, parkProbeMax = prevMin, prevMax })

	item, err := fx.svc.Apply(Command{
		Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("parked item"),
	}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}

	fx.server.setOffline(true)
	x, err := fx.svc.SubmitWork(fx.sshSpec(), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	// With a 300ms deadline the parked window can close between polls, so wait
	// for the terminal state and prove the park through its journaled reason.
	settled := fx.waitState(t, x.DispatchID, WorkFailed)
	if settled.ParkedReason != "node_offline" {
		t.Fatalf("execution must have parked before expiring: %+v", settled)
	}
	if settled.Receipt == nil || settled.Receipt.Error != ParkDeadlineExceeded {
		t.Fatalf("deadline receipt: %+v", settled.Receipt)
	}

	// The item outcome is already visible right after the settle — atomic,
	// no waiting — including the needs_you move on failure.
	view, err := fx.svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Item.Status != StatusNeedsYou {
		t.Fatalf("expired park must move the item to needs_you: %s", view.Item.Status)
	}
	foundComment := false
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			foundComment = true
		}
	}
	if !foundComment {
		t.Fatal("outcome comment missing after deadline expiry")
	}
}

func TestSSHParkDeadlineConstantMatchesWisle(t *testing.T) {
	// Wisle execution-parking.js DEFAULT_PARK_DEADLINE_MS is 30 minutes; the
	// production default must match (tests override the variable).
	if ParkDeadlineMs != 30*60*1000 {
		t.Fatalf("ParkDeadlineMs = %d, want 30 minutes", ParkDeadlineMs)
	}
}

// --- helpers ---

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitOut(t, dir, args...)
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

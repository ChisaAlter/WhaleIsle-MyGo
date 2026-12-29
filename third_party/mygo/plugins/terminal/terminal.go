// Package terminal is a terminal for MyGo's native UI: a view that runs a
// shell, or any program, in a pseudo-terminal, with the terminal emulator
// of Ghostty, libghostty-vt, and draws it with package ui.
//
//	term, err := terminal.New(terminal.Options{})
//	...
//	mygo.NewWindow(mygo.WindowOptions{Title: "Terminal", Content: ui.View(func(c ui.Frame) {
//		terminal.View(c, term).Fill()
//	})})
//
// It does what terminals do: colors, styles and Unicode (wide characters,
// emoji, grapheme clusters), the scrollback with reflow on resize, the
// alternate screen of full-screen programs, the keyboard as legacy
// sequences or the Kitty keyboard protocol, mouse reporting, bracketed
// paste, focus reports, synchronized output, hyperlinks (OSC 8), titles,
// the working directory (OSC 7) and the clipboard (OSC 52). Selecting with
// the pointer copies as Ghostty does: a drag selects cells, a double click
// words and a triple click lines; Option (macOS) or Alt drags a rectangle.
//
// libghostty-vt is a native library loaded at run time, with no cgo: `mygo
// build` and `mygo dev` put the build this package binds into the app, and
// programs run without them, as with `go run` and `go test`, download it
// once into the user's cache. See LibraryPath.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/terminal/internal/pty"
	"github.com/egoist/mygo/plugins/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

// Options configure a terminal.
type Options struct {
	// Command is the program the terminal runs and its arguments. Empty
	// runs the user's shell as a login shell, as terminal apps do: $SHELL,
	// else /bin/zsh on macOS and /bin/sh elsewhere; PowerShell on Windows.
	Command []string
	// Dir is the working directory of the program: the user's home
	// directory when empty.
	Dir string
	// Env adds to the environment of the program, as "KEY=value". The
	// terminal sets TERM=xterm-256color and COLORTERM=truecolor, and LANG
	// to a UTF-8 locale when no locale is set, as when the app starts from
	// the Finder.
	Env []string
	// Conn connects the terminal to something other than a program, such
	// as a remote shell: what the terminal reads from it shows, and what
	// is typed is written to it. Command, Dir and Env are then ignored. A
	// Conn with a method Resize(cols, rows int) error is told the size.
	Conn io.ReadWriteCloser
	// PTYResizeDelay debounces geometry sent to a local program while the
	// emulator reflows immediately. Zero keeps immediate resizing. Conn is
	// unaffected; a pending local resize is flushed before Close.
	PTYResizeDelay time.Duration
	// ReadOnly blocks all outgoing input while retaining local selection/copy.
	ReadOnly bool
	// CanCopy optionally validates selection ownership at every copy action.
	CanCopy func() bool
	// LinkAt optionally resolves a printed target at its terminal column.
	// runeColumns maps each rune in text to its rendered cell column. It is
	// called while reading the emulator and must not call Terminal methods.
	// An empty result keeps the built-in URL detection.
	LinkAt func(text string, runeColumns []int, column int) string
	// OnLinkActivate handles a Ctrl/Command-click target outside the emulator
	// lock. Returning true consumes it; false retains the default URL opener.
	OnLinkActivate func(target string) bool

	// Font is the font of the text: the system's monospaced font at 13
	// DIPs when zero.
	Font Font
	// Theme sets the colors, and DarkTheme those in dark windows when set,
	// as Ghostty's theme = light:…,dark:… does (GhosttyTheme returns
	// Ghostty's themes). Without either, the terminal follows the window's
	// light or dark appearance, with LightTheme and DarkTheme.
	Theme, DarkTheme *Theme
	// Cursor is the shape of the cursor, which programs may change, and
	// NoBlink keeps it from blinking unless a program asks it to.
	Cursor  CursorStyle
	NoBlink bool
	// Scrollback is about how many bytes of output the terminal keeps above
	// the screen: 10 MB when zero, none when negative.
	Scrollback int
	// OptionAsAlt makes Option on macOS the Alt key of programs (Meta),
	// rather than the key that types accented letters and symbols.
	OptionAsAlt bool
	// Transparent leaves the terminal's background undrawn, so that what
	// is under the view shows through, as the window's material or an
	// element's translucent background, as Ghostty's background-opacity
	// does: cells with a background color of their own still draw it.
	// Give the theme the background the view shows on, which the text
	// under a block cursor takes.
	Transparent bool

	// OnTitle, OnExit, OnBell and OnNotify run on a goroutine of the
	// terminal when a program sets the title, when the program (or Conn)
	// ends, when it rings the bell, and when it asks for a desktop
	// notification (OSC 9, OSC 777). Calls to the terminal are safe in
	// them.
	OnTitle  func(title string)
	OnExit   func(code int)
	OnBell   func()
	OnNotify func(title, body string)
}

// CursorStyle is the shape of the cursor.
type CursorStyle int

const (
	CursorBlock CursorStyle = iota
	CursorBar
	CursorUnderline
)

// Terminal is a terminal emulator and the program it runs. Its methods are
// safe from any goroutine.
type Terminal struct {
	opts Options
	in   inputQueue

	// mu guards the emulator, which the reader changes and frames read.
	mu             sync.Mutex
	term           *vt.Terminal
	size           gridSize
	events         events
	closed         bool
	contentVersion uint64
	search         searchController
	commands       commandBlocks
	clipOut        []string // what programs copied, for the view to write
	// src is the program's pseudo-terminal, or Conn: nil until the
	// program starts, from launch, its options.
	src              io.ReadWriteCloser
	proc             *pty.PTY
	launch           *pty.Options
	starting         bool
	timer            *time.Timer // starts the program when no view does
	ptyResizeTimer   *time.Timer // mu guards pending local program geometry
	ptyResizeVersion uint64

	srcOnce sync.Once
	srcErr  error
	// connMu guards the size Conn is told, from a goroutine at a time.
	connMu   sync.Mutex
	connSize gridSize
	connBusy bool

	// rmu guards what frames draw from: the render state, which a
	// program's synchronized update (mode 2026) holds.
	rmu       sync.Mutex
	rs        *vt.RenderState
	held      bool
	heldSince time.Time

	draw     atomic.Pointer[func()] // asks for a frame of the view
	done     chan struct{}
	doneOnce sync.Once
	code     atomic.Int64

	// curTheme is the view's theme, for the program's questions; t.mu
	// guards it. v is the view's state, on the main thread.
	curTheme      *Theme
	v             *view
	onContextMenu func(*ui.Menu)
}

// gridSize is the size of the screen in cells and of a cell in pixels.
type gridSize struct{ cols, rows, cellW, cellH int }

// events are what a program did while the reader wrote its output, for
// the callbacks, which run once the lock is released.
type events struct {
	title  bool
	bells  int
	notify [][2]string
}

// commandBlocks tracks the shell commands OSC 133 reports, by the row of
// their primary prompt in the terminal's scrollback coordinate space.
type commandPrompt struct {
	row   int
	id    vt.RowID
	hasID bool
}

type commandBlocks struct {
	current    int
	prompts    []commandPrompt
	exits      map[int]int
	generation uint64
}

type commandSnapshot struct {
	prompts    []commandPrompt
	exits      map[int]int
	generation uint64
}

// CommandMark is a command's primary prompt row and, when the shell
// reported it, the command's exit code.
type CommandMark struct {
	Row      int
	ExitCode int
	HasExit  bool
}

func (c *commandBlocks) reset() {
	c.current = -1
	c.prompts = nil
	c.exits = nil
	c.generation++
}

func (c *commandBlocks) start(row int) {
	c.current = row
	c.generation++
	if len(c.prompts) == 0 || c.prompts[len(c.prompts)-1].row != row {
		c.prompts = append(c.prompts, commandPrompt{row: row})
	}
	const maxTracked = 512
	for len(c.prompts) > maxTracked {
		delete(c.exits, c.prompts[0].row)
		c.prompts = c.prompts[1:]
	}
}

func (c *commandBlocks) finish(code int) {
	if c.current < 0 {
		return
	}
	if c.exits == nil {
		c.exits = map[int]int{}
	}
	c.exits[c.current] = code
	c.current = -1
	c.generation++
}

// New makes a terminal running opts.Command, or connected to opts.Conn.
// The program starts once a view shows the terminal, at the size of the
// view, or half a second later at 80×24 when none does.
func New(opts Options) (*Terminal, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	opts.Font.Features = append([]string(nil), opts.Font.Features...)
	t := &Terminal{opts: opts, done: make(chan struct{})}
	t.commands.current = -1
	t.SetReadOnly(opts.ReadOnly)
	t.size = gridSize{80, 24, 8, 16}
	var err error
	t.term, err = vt.NewTerminal(80, 24, vt.Effects{
		WritePTY:     func(p []byte) { t.in.push(append([]byte(nil), p...), false) },
		Bell:         func() { t.events.bells++ },
		TitleChanged: func() { t.events.title = true },
		RenderHold:   t.renderHold,
		Clipboard: func(text string, primary bool) bool {
			if !primary {
				t.clipOut = append(t.clipOut, text)
				t.redraw()
			}
			return !primary
		},
		Size: func() (int, int, int, int) { return t.size.cols, t.size.rows, t.size.cellW, t.size.cellH },
		Dark: func() bool { return t.curTheme == nil || t.curTheme.dark() },
		Notify: func(title, body string) {
			t.events.notify = append(t.events.notify, [2]string{title, body})
		},
		SemanticPrompt: t.semanticPrompt,
		Reset:          t.commands.reset,
	})
	if err != nil {
		return nil, err
	}
	t.term.SetTerminfoName("xterm-256color")
	// Grapheme clusters take the cells of their width, as in Ghostty:
	// emoji with modifiers and joined emoji take two.
	t.term.SetModeDefault(vt.ModeGraphemes, true)
	switch {
	case opts.Scrollback < 0:
		t.term.SetScrollback(0)
	case opts.Scrollback > 0:
		t.term.SetScrollback(opts.Scrollback)
	default:
		t.term.SetScrollback(10 << 20)
	}
	t.term.SetDefaultCursor(vtCursor(opts.Cursor), !opts.NoBlink)
	if t.rs, err = vt.NewRenderState(); err != nil {
		t.term.Free()
		return nil, err
	}
	if opts.Conn != nil {
		t.src = opts.Conn
		t.run()
		return t, nil
	}
	path, args, err := command(opts.Command)
	if err != nil {
		t.rs.Free()
		t.term.Free()
		return nil, err
	}
	dir := opts.Dir
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	t.launch = &pty.Options{Path: path, Args: args, Dir: dir, Env: environment(opts.Env)}
	if runtime.GOOS == "windows" {
		// ConPTY keeps a screen of its own, which a resize pulling rows
		// back from the scrollback would disagree with.
		t.term.SetResizePullBack(false)
	}
	// The program starts once a view knows the size of the screen, so
	// that it draws its first screen at that size; a terminal no view
	// shows starts after half a second, at 80×24.
	t.mu.Lock()
	t.timer = time.AfterFunc(500*time.Millisecond, func() {
		t.mu.Lock()
		o := t.launch
		t.launch = nil
		if o != nil {
			t.starting = true
		}
		t.mu.Unlock()
		t.start(o)
	})
	t.mu.Unlock()
	return t, nil
}

// run reads the output and writes the input of the program, or Conn.
func (t *Terminal) run() {
	go t.read()
	go t.in.run(t.src)
}

var (
	startPTY        = pty.Start
	hangupKillDelay = 2 * time.Second
)

// start starts the program of launch, which the caller took, in a
// pseudo-terminal of the screen's size.
func (t *Terminal) start(o *pty.Options) {
	if o == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.starting = false
		t.mu.Unlock()
		t.code.Store(-1)
		t.finish()
		return
	}
	s := t.size
	t.mu.Unlock()
	o.Cols, o.Rows, o.Width, o.Height = s.cols, s.rows, s.cols*s.cellW, s.rows*s.cellH
	proc, err := startPTY(*o)
	if err != nil {
		t.mu.Lock()
		t.starting = false
		t.mu.Unlock()
		t.write([]byte("\x1b[31m" + err.Error() + "\x1b[0m"))
		t.code.Store(-1)
		t.finish()
		return
	}
	t.mu.Lock()
	t.starting = false
	if t.closed {
		t.mu.Unlock()
		t.code.Store(-1)
		go io.Copy(io.Discard, proc)
		_ = proc.Close()
		_ = proc.Kill()
		select {
		case <-proc.Exited():
		case <-time.After(time.Second):
		}
		t.finish()
		return
	}
	t.proc, t.src = proc, proc
	if t.size != s {
		// Resized while it started.
		proc.Resize(t.size.cols, t.size.rows, t.size.cols*t.size.cellW, t.size.rows*t.size.cellH)
	}
	t.mu.Unlock()
	go func() {
		code, _ := proc.Wait()
		t.code.Store(int64(code))
		// What the program wrote before exiting is still to be read; then
		// hang up whatever else has the terminal, as terminal apps do.
		select {
		case <-t.done:
		case <-time.After(100 * time.Millisecond):
			proc.Close()
		}
	}()
	t.run()
}

// command returns the program to run and its arguments, with args[0] its
// name: the user's shell as a login shell ("-zsh") when cmd is empty.
func command(cmd []string) (path string, args []string, err error) {
	if len(cmd) > 0 {
		path, err = exec.LookPath(cmd[0])
		if err != nil {
			return "", nil, err
		}
		return path, cmd, nil
	}
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe", os.Getenv("COMSPEC"), "cmd.exe"} {
			if p, err := exec.LookPath(name); name != "" && err == nil {
				return p, []string{name}, nil
			}
		}
		return "", nil, errors.New("terminal: no shell found")
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		}
	}
	return shell, []string{"-" + filepath.Base(shell)}, nil
}

// environment returns the environment of the program: this process's with
// the terminal's variables and extra.
func environment(extra []string) []string {
	env := os.Environ()
	set := func(kv string) {
		k, _, _ := strings.Cut(kv, "=")
		for i, e := range env {
			if strings.HasPrefix(e, k+"=") {
				env[i] = kv
				return
			}
		}
		env = append(env, kv)
	}
	set("TERM=xterm-256color")
	set("COLORTERM=truecolor")
	if runtime.GOOS != "windows" && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		set("LANG=en_US.UTF-8")
	}
	for _, kv := range extra {
		set(kv)
	}
	return env
}

// read processes the program's output until it ends.
func (t *Terminal) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := t.src.Read(buf)
		if n > 0 {
			t.write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	t.ended()
}

// write processes output, then runs the callbacks of what it did.
func (t *Terminal) write(p []byte) {
	t.mu.Lock()
	var ev events
	var title string
	if t.term != nil {
		t.term.Write(p)
		t.contentVersion++
		ev, t.events = t.events, events{}
		if ev.title {
			title = t.term.Title()
		}
	}
	t.mu.Unlock()
	t.fire(ev, title)
	t.redraw()
}

// semanticPrompt tracks the primary prompt rows shells report with OSC
// 133; t.mu is held. Rows use the same coordinates as Scrollbar: zero is
// the first row of the scrollback. Horizontal reflow can move rows, so a
// resize of the columns clears the marks.
func (t *Terminal) semanticPrompt(ev vt.SemanticPromptEvent) {
	if t.term == nil {
		return
	}
	switch ev.Kind {
	case vt.SemanticPromptStart:
		if ev.PromptKind != vt.SemanticPromptPrimary {
			return
		}
		_, y := t.term.Cursor()
		sb := t.term.Scrollbar()
		row := int(sb.Total) - int(sb.Len) + y
		if row >= 0 {
			t.commands.start(row)
		}
	case vt.SemanticCommandEnd:
		if ev.HasExit {
			t.commands.finish(ev.ExitCode)
		}
	}
}

// CommandMarks returns the shell commands OSC 133 reported, oldest first.
func (t *Terminal) CommandMarks() []CommandMark {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	marks := make([]CommandMark, 0, len(t.commands.prompts))
	for _, prompt := range t.commands.prompts {
		code, ok := t.commands.exits[prompt.row]
		marks = append(marks, CommandMark{Row: prompt.row, ExitCode: code, HasExit: ok})
	}
	return marks
}

func (t *Terminal) commandSnapshotLocked() commandSnapshot {
	snapshot := commandSnapshot{
		prompts:    append([]commandPrompt(nil), t.commands.prompts...),
		generation: t.commands.generation,
	}
	if len(t.commands.exits) != 0 {
		snapshot.exits = make(map[int]int, len(t.commands.exits))
		for row, code := range t.commands.exits {
			snapshot.exits[row] = code
		}
	}
	return snapshot
}

// finishCommandValidation records row identities seen in a frame, or drops
// all command marks when a row number no longer denotes its original prompt.
// Scrollback eviction shifts every row number, so one proven mismatch makes
// the remaining unvalidated marks unsafe too.
func (t *Terminal) finishCommandValidation(snapshot commandSnapshot, ids map[int]vt.RowID, drift bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if drift {
		t.commands.reset()
		return
	}
	if t.commands.generation != snapshot.generation {
		return
	}
	for i := range t.commands.prompts {
		prompt := &t.commands.prompts[i]
		if id, ok := ids[prompt.row]; ok && !prompt.hasID {
			prompt.id = id
			prompt.hasID = true
		}
	}
}

// ScrollToPrompt scrolls the previous or next primary shell prompt to the
// top of the viewport. It reports whether a prompt in that direction
// exists; nothing scrolls when the shell emits no OSC 133.
func (t *Terminal) ScrollToPrompt(previous bool) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil || len(t.commands.prompts) == 0 {
		return false
	}
	sb := t.term.Scrollbar()
	reference := int(sb.Offset)
	if previous && t.term.AtBottom() {
		// Rows in the bottom page below the first visible row cannot be put
		// at the top without overscan. Navigate to the newest prompt that can.
		reference = int(sb.Total) - int(sb.Len)
	}
	target := -1
	if previous {
		for i := len(t.commands.prompts) - 1; i >= 0; i-- {
			row := t.commands.prompts[i].row
			if row < reference {
				target = row
				break
			}
		}
	} else {
		for _, prompt := range t.commands.prompts {
			row := prompt.row
			if row > reference {
				target = row
				break
			}
		}
	}
	if target < 0 {
		return false
	}
	t.term.ScrollToRow(target)
	return true
}

func (t *Terminal) fire(ev events, title string) {
	o := &t.opts
	if ev.title && o.OnTitle != nil {
		o.OnTitle(title)
	}
	for range ev.bells {
		if o.OnBell != nil {
			o.OnBell()
		}
	}
	for _, n := range ev.notify {
		if o.OnNotify != nil {
			o.OnNotify(n[0], n[1])
		}
	}
}

// ended marks the program ended, once its output did.
func (t *Terminal) ended() {
	t.closeSrc()
	if t.proc != nil {
		code, _ := t.proc.Wait()
		t.code.Store(int64(code))
	}
	t.mu.Lock()
	if t.term != nil && !t.closed {
		msg := "[Process exited]"
		if code := t.code.Load(); code != 0 {
			msg = fmt.Sprintf("[Process exited with code %d]", code)
		}
		if t.opts.Conn != nil {
			msg = "[Disconnected]"
		}
		if x, _ := t.term.Cursor(); x > 0 {
			msg = "\r\n" + msg
		}
		t.term.Write([]byte("\x1b[0;2m" + msg + "\x1b[0m"))
		t.contentVersion++
	}
	t.mu.Unlock()
	t.finish()
}

// finish closes Done and calls OnExit, once.
func (t *Terminal) finish() {
	t.doneOnce.Do(func() {
		close(t.done)
		t.in.close()
		if t.opts.OnExit != nil {
			t.opts.OnExit(int(t.code.Load()))
		}
		t.redraw()
	})
}

// Done is closed once the program exited (or Conn ended).
func (t *Terminal) Done() <-chan struct{} { return t.done }

// ExitCode returns the exit code of the program once it exited: 128 plus
// the signal's number for a program a signal killed, -1 for one that
// could not start.
func (t *Terminal) ExitCode() int { return int(t.code.Load()) }

// Title returns the title the program set (OSC 0, OSC 2).
func (t *Terminal) Title() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Title()
}

// Dir returns the working directory the shell reported (OSC 7, which the
// shells of macOS report), or "".
func (t *Terminal) Dir() string {
	t.mu.Lock()
	pwd := ""
	if t.term != nil {
		pwd = t.term.Pwd()
	}
	t.mu.Unlock()
	return fileURLPath(pwd)
}

// SetFont changes the font, as Options.Font.
// set them, as for zooming.
func (t *Terminal) SetFont(f Font) {
	f.Features = append([]string(nil), f.Features...)
	t.mu.Lock()
	t.opts.Font = f
	t.mu.Unlock()
	t.redraw()
}

// SetTheme changes the colors, as Options.Theme and DarkTheme.
func (t *Terminal) SetTheme(theme, dark *Theme) {
	t.mu.Lock()
	t.opts.Theme, t.opts.DarkTheme = theme, dark
	t.mu.Unlock()
	t.redraw()
}

// Size returns the size of the screen in cells.
func (t *Terminal) Size() (cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size.cols, t.size.rows
}

// Text returns the text of the screen and its scrollback, with the lines a
// program's long output wrapped joined.
func (t *Terminal) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Text()
}

// ClearSelection dismisses the current selection without sending program input.
func (t *Terminal) ClearSelection() {
	t.mu.Lock()
	if t.term != nil {
		t.term.SetSelection(nil)
	}
	t.mu.Unlock()
	t.redraw()
}

// Resize sets the size of the screen in cells, for a terminal no view
// shows, as one a server keeps for a session while no window does: a view
// sets the size of the terminal it shows.
func (t *Terminal) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resize(gridSize{max(cols, 1), max(rows, 1), t.size.cellW, t.size.cellH})
}

// Snapshot returns what the terminal shows as escape sequences: its
// scrollback and screen with their styles, the cursor and the modes
// programs set. Fed to a new terminal of the same size, it shows the same,
// as a terminal attaching again to a session a server keeps.
func (t *Terminal) Snapshot() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil
	}
	return t.term.VT()
}

// Send sends data to the program as if typed.
func (t *Terminal) Send(data []byte) {
	if len(data) > 0 {
		t.in.push(append([]byte(nil), data...), true)
	}
}

// Paste pastes text, bracketed when the program asks (mode 2004), so that
// it does not run as commands as it would typed.
func (t *Terminal) Paste(text string) {
	if t.ReadOnly() {
		return
	}
	t.mu.Lock()
	if t.term == nil {
		t.mu.Unlock()
		return
	}
	data := vt.EncodePaste(text, t.term.Mode(vt.ModeBracketedPaste))
	t.term.ScrollToBottom()
	t.mu.Unlock()
	t.Send(data)
	t.redraw()
}

// Feed shows data as if the program wrote it: text and escape sequences.
func (t *Terminal) Feed(data []byte) { t.write(data) }

const closeWaitGrace = 500 * time.Millisecond

// Close closes the terminal: the program is hung up (SIGHUP), or Conn
// closed, and the terminal frees its memory. A view of it then shows
// nothing. Close returns without waiting for the program to exit.
func (t *Terminal) Close() error {
	if t == nil {
		return nil
	}
	err, _, _ := t.close(true)
	return err
}

// CloseWait closes the terminal, waits up to a grace window for the program to
// exit after hangup, escalates to Kill if needed, and waits until the process
// exits or ctx expires.
func (t *Terminal) CloseWait(ctx context.Context) error {
	if t == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err, proc, starting := t.close(false)
	if proc != nil {
		if waitErr := waitProcessExit(ctx, proc); waitErr != nil && err == nil {
			err = waitErr
		}
		return err
	}
	if starting {
		select {
		case <-t.done:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
		}
	}
	return err
}

func (t *Terminal) close(asyncKill bool) (error, *pty.PTY, bool) {
	t.mu.Lock()
	if t.closed {
		proc, starting := t.proc, t.starting
		t.mu.Unlock()
		return nil, proc, starting
	}
	t.flushPTYResizeLocked()
	t.closed = true
	t.search.bumpGenLocked()
	t.search.pending = false
	t.search.pendingScrollToActive = false
	searchDone := t.search.workerDone
	src, proc, waiting, starting := t.src, t.proc, t.launch != nil, t.starting
	t.launch = nil
	if t.timer != nil {
		t.timer.Stop()
	}
	t.mu.Unlock()
	if searchDone != nil {
		<-searchDone
	}
	var err error
	switch {
	case src != nil:
		err = t.closeSrc()
	case waiting:
		// The program never started; one starting finishes itself.
		t.code.Store(-1)
		t.finish()
	}
	if proc != nil && asyncKill {
		killAfterHangup(proc)
	}
	t.in.close()
	// The reader may be writing to the emulator, and a frame drawing it:
	// free it under the locks.
	t.mu.Lock()
	t.rmu.Lock()
	t.clearSearchLocked()
	if t.term != nil {
		t.term.Free()
		t.term = nil
	}
	if t.rs != nil {
		t.rs.Free()
		t.rs = nil
	}
	t.rmu.Unlock()
	t.mu.Unlock()
	t.redraw()
	return err, proc, starting
}

func waitProcessExit(ctx context.Context, proc *pty.PTY) error {
	select {
	case <-proc.Exited():
		_ = proc.Kill()
		return nil
	default:
	}
	grace := closeWaitGrace
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = proc.Kill()
			select {
			case <-proc.Exited():
				return nil
			default:
				return ctx.Err()
			}
		}
		if half := remaining / 2; half < grace {
			grace = half
		}
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-proc.Exited():
		_ = proc.Kill()
		return nil
	case <-ctx.Done():
		_ = proc.Kill()
		select {
		case <-proc.Exited():
			return nil
		default:
			return ctx.Err()
		}
	case <-timer.C:
	}
	_ = proc.Kill()
	select {
	case <-proc.Exited():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// closeSrc closes the program's pseudo-terminal, or Conn, once.
func (t *Terminal) closeSrc() error {
	t.srcOnce.Do(func() { t.srcErr = t.src.Close() })
	return t.srcErr
}

// killAfterHangup kills proc if it ignores the hangup after closing,
// and cleans up any surviving processes in its session after it exits.
func killAfterHangup(proc *pty.PTY) {
	if proc == nil {
		return
	}
	delay := hangupKillDelay
	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-proc.Exited():
			_ = proc.Kill()
		case <-timer.C:
			_ = proc.Kill()
		}
	}()
}

// resizeConn tells Conn the size of the screen, from a goroutine, the
// latest size only once it told the one before.
func (t *Terminal) resizeConn(c interface{ Resize(cols, rows int) error }, s gridSize) {
	t.connMu.Lock()
	defer t.connMu.Unlock()
	t.connSize = s
	if t.connBusy {
		return
	}
	t.connBusy = true
	go func() {
		sent := gridSize{}
		for {
			t.connMu.Lock()
			s := t.connSize
			if s == sent {
				t.connBusy = false
				t.connMu.Unlock()
				return
			}
			t.connMu.Unlock()
			if !t.ReadOnly() {
				c.Resize(s.cols, s.rows)
			}
			sent = s
		}
	}()
}

// resize sets the size of the screen, from the view; t.mu is held.
func (t *Terminal) resize(s gridSize) {
	if t.term == nil {
		return
	}
	if o := t.launch; o != nil {
		t.launch = nil
		t.starting = true
		t.timer.Stop()
		defer func() { go t.start(o) }() // at this size
	}
	// A remote connection can preserve its authoritative grid while read-only
	// and bound writable resize proposals to its Host limits.
	if conn, ok := t.src.(interface {
		TerminalSize(cols, rows int) (int, int)
	}); ok {
		s.cols, s.rows = conn.TerminalSize(s.cols, s.rows)
		s.cols, s.rows = max(1, s.cols), max(1, s.rows)
	}
	if s == t.size {
		return
	}
	if s.cols != t.size.cols {
		t.commands.reset()
	}
	t.size = s
	t.term.Resize(s.cols, s.rows, s.cellW, s.cellH)
	t.contentVersion++
	if t.ReadOnly() {
		return
	}
	switch src := t.src.(type) {
	case *pty.PTY:
		if t.opts.PTYResizeDelay <= 0 {
			src.Resize(s.cols, s.rows, s.cols*s.cellW, s.rows*s.cellH)
		} else {
			if t.ptyResizeTimer != nil {
				t.ptyResizeTimer.Stop()
			}
			t.ptyResizeVersion++
			version := t.ptyResizeVersion
			t.ptyResizeTimer = time.AfterFunc(t.opts.PTYResizeDelay, func() {
				t.mu.Lock()
				defer t.mu.Unlock()
				if !t.closed && version == t.ptyResizeVersion {
					t.flushPTYResizeLocked()
				}
			})
		}
	case interface{ Resize(cols, rows int) error }:
		t.resizeConn(src, s)
	}
}

// FlushPTYResize sends the final local program size before hiding a view.
// It neither changes the grid nor sends a remote Conn resize.
func (t *Terminal) FlushPTYResize() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushPTYResizeLocked()
}

func (t *Terminal) flushPTYResizeLocked() {
	if t.ptyResizeTimer == nil {
		return
	}
	t.ptyResizeTimer.Stop()
	t.ptyResizeTimer = nil
	t.ptyResizeVersion++
	if src, ok := t.src.(*pty.PTY); ok && !t.closed && !t.ReadOnly() {
		s := t.size
		src.Resize(s.cols, s.rows, s.cols*s.cellW, s.rows*s.cellH)
	}
}

// renderHold starts or ends a program's synchronized update, during which
// frames show the screen as it was when it started; t.mu is held.
func (t *Terminal) renderHold(held bool) {
	t.rmu.Lock()
	if held && t.rs != nil {
		t.rs.Update(t.term)
		t.heldSince = time.Now()
	}
	t.held = held
	t.rmu.Unlock()
}

// redraw asks the view for a frame.
func (t *Terminal) redraw() {
	if f := t.draw.Load(); f != nil {
		(*f)()
	}
}

// fileURLPath returns the path of a file URL, as shells report their
// directory (file://host/path), or s when it is not one.
func fileURLPath(s string) string {
	rest, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[i:]
	}
	return unescapePath(rest)
}

func unescapePath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, ok := unhex(s[i+1]); ok {
				if w, ok := unhex(s[i+2]); ok {
					b.WriteByte(v<<4 | w)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// inputQueue writes what is typed to the program in order, from a
// goroutine of its own: a program that does not read its input must not
// block the reader, which answers its queries.
type inputQueue struct {
	mu       sync.Mutex
	cond     *sync.Cond
	queue    []terminalInput
	closed   bool
	readOnly bool
}

func (q *inputQueue) init() {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
}

type terminalInput struct {
	data  []byte
	typed bool
}

func (q *inputQueue) push(p []byte, typed bool) {
	q.mu.Lock()
	q.init()
	if !q.closed && !q.readOnly {
		q.queue = append(q.queue, terminalInput{data: p, typed: typed})
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *inputQueue) close() {
	q.mu.Lock()
	q.init()
	q.closed = true
	q.queue = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *inputQueue) run(w io.Writer) {
	user, _ := w.(interface{ WriteUserInput([]byte) (int, error) })
	for {
		q.mu.Lock()
		q.init()
		for len(q.queue) == 0 && !q.closed {
			q.cond.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return
		}
		p := q.queue[0]
		q.queue = q.queue[1:]
		q.mu.Unlock()
		write := w.Write
		if p.typed && user != nil {
			write = user.WriteUserInput
		}
		if _, err := write(p.data); err != nil {
			q.close()
			return
		}
	}
}

func vtCursor(s CursorStyle) vt.CursorStyle {
	switch s {
	case CursorBar:
		return vt.CursorBar
	case CursorUnderline:
		return vt.CursorUnderline
	}
	return vt.CursorBlock
}

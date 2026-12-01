package session

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"sync"

	"whaleisle/internal/desktop/imagepreview"
	"whaleisle/internal/state"
)

// OpenInAppFailure classifies the user-facing outcome of an open-in-app launch.
type OpenInAppFailure uint8

const (
	OpenInAppFailureNone OpenInAppFailure = iota
	OpenInAppFailureOpen
	OpenInAppFailureSave
)

// OpenInAppEntry is one installed application discovered from the Host.
type OpenInAppEntry struct {
	ID   string
	Icon any
}

// OpenInAppView is the immutable published view of OpenInAppController.
type OpenInAppView struct {
	Apps     []OpenInAppEntry
	Choice   string
	Busy     bool
	ViewPath string
	Failure  OpenInAppFailure
	Closed   bool
}

// Preferred returns the remembered application if installed, else the first
// discovered application.
func (v OpenInAppView) Preferred() (OpenInAppEntry, bool) {
	if len(v.Apps) == 0 {
		return OpenInAppEntry{}, false
	}
	for _, app := range v.Apps {
		if app.ID == v.Choice {
			return app, true
		}
	}
	return v.Apps[0], true
}

// OpenInAppController owns Host availability discovery, off-UI icon loading,
// and directory launch lifecycle for the conversation header open-in-app menu.
// Availability and decoded icons survive Session/page navigation while the
// captured Host owns their carrier.
type OpenInAppController struct {
	mu           sync.Mutex
	pub          state.Published[OpenInAppView]
	known        func(string) bool
	decodeIcon   func([]byte) (any, error)
	source       *OpenInAppSource
	key          string
	ctx          context.Context
	cancel       context.CancelFunc
	closed, busy bool
	apps         []OpenInAppEntry
	choice       string
	save         func(string) error
	notify       func()
	rendered     bool
	viewPath     string
	viewEpoch    uint64
	failure      OpenInAppFailure
}

// NewOpenInAppController creates a controller bound to the saved default choice.
func NewOpenInAppController(
	choice string,
	known func(string) bool,
	decodeIcon func([]byte) (any, error),
	save func(string) error,
) *OpenInAppController {
	c := &OpenInAppController{
		choice:     choice,
		known:      known,
		decodeIcon: decodeIcon,
		save:       save,
	}
	c.publishLocked()
	return c
}

func (c *OpenInAppController) publishLocked() {
	var apps []OpenInAppEntry
	if len(c.apps) > 0 {
		apps = append([]OpenInAppEntry(nil), c.apps...)
	}
	c.pub.Publish(OpenInAppView{
		Apps:     apps,
		Choice:   c.choice,
		Busy:     c.busy,
		ViewPath: c.viewPath,
		Failure:  c.failure,
		Closed:   c.closed,
	})
}

// Published returns the current immutable OpenInAppView without locking on
// idle reads.
func (c *OpenInAppController) Published() *state.Version[OpenInAppView] {
	if v := c.pub.Load(); v != nil {
		return v
	}
	c.mu.Lock()
	if c.pub.Load() == nil {
		c.publishLocked()
	}
	c.mu.Unlock()
	return c.pub.Load()
}

// ObserveHost runs even while the header is absent. A failed catalog read stays
// empty for this Host, matching the once-per-controller source load contract.
func (c *OpenInAppController) ObserveHost(store *Store) {
	if c == nil {
		return
	}
	var source *OpenInAppSource
	if store != nil {
		source = store.OpenInAppSource()
	}
	key := ""
	if source != nil {
		key = source.Key()
	}
	c.mu.Lock()
	if c.closed || key == c.key {
		c.mu.Unlock()
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	c.source, c.key, c.apps, c.busy = source, key, nil, false
	c.retireViewLocked()
	c.publishLocked()
	if source == nil {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.ctx, c.cancel = ctx, cancel
	c.mu.Unlock()

	go func() {
		ids, _ := source.Applications(ctx)
		apps := make([]OpenInAppEntry, 0, len(ids))
		seen := make(map[string]bool)
		for _, id := range ids {
			if (c.known == nil || c.known(id)) && !seen[id] {
				apps = append(apps, OpenInAppEntry{ID: id})
				seen[id] = true
			}
		}
		c.mu.Lock()
		if !c.currentLocked(source, key, ctx) {
			c.mu.Unlock()
			return
		}
		c.apps = apps
		notify := c.notify
		c.publishLocked()
		c.mu.Unlock()
		if notify != nil {
			notify()
		}
		for _, app := range apps {
			app := app
			go c.loadIcon(source, key, ctx, app.ID)
		}
	}()
}

func (c *OpenInAppController) currentLocked(source *OpenInAppSource, key string, ctx context.Context) bool {
	return !c.closed && c.source == source && c.key == key && ctx.Err() == nil && source.Current()
}

func (c *OpenInAppController) loadIcon(source *OpenInAppSource, key string, ctx context.Context, id string) {
	if c.decodeIcon == nil {
		return
	}
	data, err := source.Icon(ctx, id)
	if err != nil {
		return
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width) > imagepreview.MaxPixels/int64(config.Height) {
		return
	}
	icon, err := c.decodeIcon(data)
	if err != nil || icon == nil {
		return
	}
	c.mu.Lock()
	if !c.currentLocked(source, key, ctx) {
		c.mu.Unlock()
		return
	}
	for i := range c.apps {
		if c.apps[i].ID == id {
			c.apps[i].Icon = icon
			break
		}
	}
	notify := c.notify
	c.publishLocked()
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
}

func (c *OpenInAppController) retireViewLocked() {
	c.viewEpoch++
	c.viewPath, c.failure = "", OpenInAppFailureNone
}

// BeginView binds the current frame's invalidation hook and workspace path,
// returning an immutable OpenInAppView for rendering.
func (c *OpenInAppController) BeginView(path string, notify func()) OpenInAppView {
	if c == nil {
		return OpenInAppView{}
	}
	c.mu.Lock()
	c.notify = notify
	if c.closed || len(c.apps) == 0 {
		c.mu.Unlock()
		return c.Published().Value
	}
	if c.viewPath != path {
		c.retireViewLocked()
		c.viewPath = path
		c.publishLocked()
	}
	c.rendered = true
	c.mu.Unlock()
	return c.Published().Value
}

// FinishFrame retires feedback owned by an unmounted initiating control while
// retaining the discovered application and icon cache.
func (c *OpenInAppController) FinishFrame() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.rendered && c.viewPath != "" {
		c.retireViewLocked()
		c.publishLocked()
	}
	c.rendered = false
	c.mu.Unlock()
}

// Close cancels all in-flight operations and releases cached entries.
func (c *OpenInAppController) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.cancel != nil {
		c.cancel()
	}
	c.apps, c.source, c.busy = nil, nil, false
	c.retireViewLocked()
	c.publishLocked()
}

// OpenCurrent launches the preferred installed application for the store's
// currently selected workspace.
func (c *OpenInAppController) OpenCurrent(store *Store) bool {
	if c == nil || store == nil {
		return false
	}
	c.ObserveHost(store)
	snap := store.Published().Value
	preferred, ok := c.Published().Value.Preferred()
	if !ok {
		return false
	}
	return c.Launch(snap.SelectedID, snap.SelectedCwd, preferred.ID, false)
}

// Launch freezes the workspace at the gesture and runs the Host open POST off
// the UI thread.
func (c *OpenInAppController) Launch(sessionID, path, app string, remember bool) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	if c.closed || c.busy || c.source == nil {
		c.mu.Unlock()
		return false
	}
	installed := false
	for _, entry := range c.apps {
		if entry.ID == app {
			installed = true
			break
		}
	}
	if !installed {
		c.mu.Unlock()
		return false
	}
	source, key, ctx, epoch := c.source, c.key, c.ctx, c.viewEpoch
	open, captureErr := source.CaptureOpen(sessionID, path, app)
	if captureErr != nil {
		c.mu.Unlock()
		return false
	}
	c.busy = true
	notify := c.notify
	c.publishLocked()
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
	go func() {
		err := open(ctx)
		c.mu.Lock()
		if !c.currentLocked(source, key, ctx) {
			c.mu.Unlock()
			return
		}
		c.busy = false
		failure := OpenInAppFailureNone
		if err != nil {
			failure = OpenInAppFailureOpen
		} else if remember {
			c.choice = app
			if c.save != nil && c.save(app) != nil {
				failure = OpenInAppFailureSave
			}
		}
		if c.viewEpoch == epoch && c.viewPath == path {
			c.failure = failure
		}
		notify := c.notify
		c.publishLocked()
		c.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
	return true
}

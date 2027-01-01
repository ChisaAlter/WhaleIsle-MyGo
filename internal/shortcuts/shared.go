package shortcuts

import (
	"fmt"
	"maps"
	"runtime"
	"strings"
	"sync"
	"whaleisle/internal/shortcutprefs"
)

// Same-action IDs confirmed against e9 ui-workspace/shortcuts.ts,
// ui-layout/index.ts, ui-titlebar/apply.ts and ui-shortcuts/index.ts.
var sharedIDs = map[string]string{
	"sidebar.toggle": "sidebar.left.toggle", "tools.toggle": "surfaces.toggle", "terminal.toggle": "terminal.drawer.toggle",
	"settings.open": "settings.open", "session.new": "session.new", "session.search": "session.search", "session.rename": "session.rename", "session.fork": "session.fork", "session.archive": "session.archive", "workspace.add": "workspace.add", "shortcuts.open": "shortcuts.open",
	"page.close": "page.close", "page.refresh": "page.refresh", "sidebar.right.toggle": "sidebar.right.toggle",
}

func CanonicalID(id string) string {
	if c := sharedIDs[id]; c != "" {
		return c
	}
	return "mygo." + id
}

var (
	platformSharedDefaultsOnce sync.Once
	platformSharedDefaults     map[string]string
	sharedDefinitionsCache     sync.Map // profile string -> []shortcutprefs.Definition
)

func sharedDefaultsForPlatform(platform string) map[string]string {
	cmds := commandsForPlatform(platform)
	d := make(map[string]string, len(cmds))
	for _, c := range cmds {
		d[c.ID] = c.Default
	}
	d["session.search"] = "Mod+K"
	d["session.rename"] = "Mod+Alt+G"
	d["harness.restart"] = "Mod+Shift+R"
	d["session.fork"] = "Mod+Alt+F"
	d["session.archive"] = "Mod+Shift+A"
	d["workspace.add"] = "Mod+O"
	// Compatibility rows remain editable, but do not introduce a second default owner.
	d["workspace.open"] = ""
	d["tools.toggle.alternate"] = ""
	return d
}

func profilePlatformGOOS(profile string) string {
	switch {
	case strings.HasSuffix(profile, ":macos"):
		return "darwin"
	case strings.HasSuffix(profile, ":windows"):
		return "windows"
	case strings.HasSuffix(profile, ":linux"):
		return "linux"
	default:
		return runtime.GOOS
	}
}

func cachedSharedDefaults() map[string]string {
	platformSharedDefaultsOnce.Do(func() {
		platformSharedDefaults = sharedDefaultsForPlatform(runtime.GOOS)
	})
	return platformSharedDefaults
}

func SharedDefaults() map[string]string {
	return maps.Clone(cachedSharedDefaults())
}

var physicalCodes = map[string]string{",": "Comma", ".": "Period", "/": "Slash", "\\": "Backslash", "`": "Backquote", ";": "Semicolon", "'": "Quote", "[": "BracketLeft", "]": "BracketRight", "-": "Minus", "=": "Equal", "ENTER": "Enter"}

func SharedBinding(raw string) (*shortcutprefs.Binding, error) {
	chord, err := parseDesktopChord(raw)
	if err != nil {
		return nil, err
	}
	return chord.PhysicalBinding(), nil
}
func LegacySharedBinding(raw string) (*shortcutprefs.Binding, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	// Legacy saved native values are explicit overrides, even equal to old defaults.
	parts := strings.Split(raw, "+")
	b := &shortcutprefs.Binding{Modifiers: []string{}}
	for _, p := range parts[:len(parts)-1] {
		switch strings.ToUpper(p) {
		case "MOD", "CTRL", "CONTROL", "CMD", "COMMAND":
			b.Modifiers = append(b.Modifiers, "primary")
		case "SHIFT":
			b.Modifiers = append(b.Modifiers, "shift")
		case "ALT":
			b.Modifiers = append(b.Modifiers, "alt")
		default:
			return nil, fmt.Errorf("unsupported modifier %s", p)
		}
	}
	key := strings.ToUpper(parts[len(parts)-1])
	b.Code = physicalCodes[key]
	if b.Code == "" {
		if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
			b.Code = "Key" + key
		} else if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
			b.Code = "Digit" + key
		} else if functionKey(key) {
			b.Code = key
		} else {
			return nil, fmt.Errorf("unsupported key %s", key)
		}
	}
	return b, nil
}

type sharedProfileItem struct {
	id         string
	hasBinding bool
	binding    shortcutprefs.Binding
	fixed      []shortcutprefs.Binding
}

type sharedProfileEntry struct {
	profile   string
	items     []sharedProfileItem
	totalMods int
	totalFix  int
}

func cloneModsSlab(mods []string, slab []string, off *int) []string {
	if mods == nil {
		return nil
	}
	if len(mods) == 0 {
		return []string{}
	}
	start := *off
	end := start + len(mods)
	dst := slab[start:end:end]
	copy(dst, mods)
	*off = end
	return dst
}

func cloneProfileDefinitions(entry *sharedProfileEntry) []shortcutprefs.Definition {
	out := make([]shortcutprefs.Definition, len(entry.items))
	var modSlab []string
	if entry.totalMods > 0 {
		modSlab = make([]string, entry.totalMods)
	}
	var fixSlab []shortcutprefs.Binding
	if entry.totalFix > 0 {
		fixSlab = make([]shortcutprefs.Binding, entry.totalFix)
	}
	modOff, fixOff := 0, 0
	for i := range entry.items {
		item := &entry.items[i]
		d := shortcutprefs.Definition{ID: item.id}
		if item.hasBinding {
			b := item.binding
			b.Modifiers = cloneModsSlab(b.Modifiers, modSlab, &modOff)
			m := make(map[string]shortcutprefs.Binding, 1)
			m[entry.profile] = b
			d.Defaults = m
		} else {
			d.Defaults = map[string]shortcutprefs.Binding{}
		}
		if item.fixed != nil {
			if len(item.fixed) == 0 {
				d.Fixed = []shortcutprefs.Binding{}
			} else {
				fs := fixSlab[fixOff : fixOff+len(item.fixed) : fixOff+len(item.fixed)]
				fixOff += len(item.fixed)
				for j, b := range item.fixed {
					b.Modifiers = cloneModsSlab(b.Modifiers, modSlab, &modOff)
					fs[j] = b
				}
				d.Fixed = fs
			}
		}
		out[i] = d
	}
	return out
}

func SharedDefinitions(profile string) []shortcutprefs.Definition {
	if cached, ok := sharedDefinitionsCache.Load(profile); ok {
		return cloneProfileDefinitions(cached.(*sharedProfileEntry))
	}
	defaults := sharedDefaultsForPlatform(profilePlatformGOOS(profile))
	fixed := FixedDefinitions()
	items := make([]sharedProfileItem, 0, len(platformCommands)+len(fixed))
	totalMods, totalFix := 0, 0
	for _, c := range platformCommands {
		v := defaults[c.ID]
		item := sharedProfileItem{id: CanonicalID(c.ID)}
		if b, _ := SharedBinding(v); b != nil {
			item.hasBinding = true
			item.binding = *b
			totalMods += len(b.Modifiers)
		}
		items = append(items, item)
	}
	for _, fd := range fixed {
		item := sharedProfileItem{id: fd.ID, fixed: fd.Fixed}
		totalFix += len(fd.Fixed)
		for _, b := range fd.Fixed {
			totalMods += len(b.Modifiers)
		}
		items = append(items, item)
	}
	entry := &sharedProfileEntry{
		profile:   profile,
		items:     items,
		totalMods: totalMods,
		totalFix:  totalFix,
	}
	sharedDefinitionsCache.Store(profile, entry)
	return cloneProfileDefinitions(entry)
}

// Fixed font and contextual commands keep their durable semantics distinct
// from remappable application commands. They reserve their physical bindings
// against native and embedded-page edits through the shared preference store.
func FixedCommands() []Command {
	return []Command{
		{"fontSize.increase", "增大字号", "Increase font size", "Mod+="},
		{"fontSize.decrease", "减小字号", "Decrease font size", "Mod+-"},
		{"file.save", "保存文件", "Save file", "Mod+S"},
		{"file.find", "在文件中查找", "Find in file", "Mod+F"},
		{"file.replace", "在文件中替换", "Replace in file", "Mod+H"},
		{"file.jumpToLine", "跳转到指定行", "Go to line", "Mod+G"},
		{"browser.focusAddressBar", "聚焦浏览器地址栏", "Focus browser address bar", "Mod+L"},
		{"composer.submitComplementary", "使用互补的 Queue／Steer 方式", "Use the complementary Queue / Steer action", "Mod+Enter"},
	}
}

func FixedDefinitions() []shortcutprefs.Definition {
	return []shortcutprefs.Definition{
		{ID: "fontSize.increase", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "Equal", Modifiers: []string{"primary"}}, {Code: "Equal", Modifiers: []string{"primary", "shift"}}}},
		{ID: "fontSize.decrease", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "Minus", Modifiers: []string{"primary"}}}},
		{ID: "file.save", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "KeyS", Modifiers: []string{"primary"}}}},
		{ID: "file.find", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "KeyF", Modifiers: []string{"primary"}}}},
		{ID: "file.replace", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "KeyH", Modifiers: []string{"primary"}}}},
		{ID: "file.jumpToLine", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "KeyG", Modifiers: []string{"primary"}}}},
		{ID: "browser.focusAddressBar", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "KeyL", Modifiers: []string{"primary"}}, {Code: "KeyD", Modifiers: []string{"alt"}}}},
		{ID: "composer.submitComplementary", Defaults: map[string]shortcutprefs.Binding{}, Fixed: []shortcutprefs.Binding{{Code: "Enter", Modifiers: []string{"primary"}}}},
	}
}
func SharedDisplay(b *shortcutprefs.Binding, platform string) string {
	if b == nil {
		return ""
	}
	key := strings.TrimPrefix(strings.TrimPrefix(b.Code, "Key"), "Digit")
	for k, c := range physicalCodes {
		if c == b.Code {
			key = k
		}
	}
	var mods []string
	primary := "control"
	if platform == "macos" || platform == "darwin" {
		primary = "meta"
	}
	for _, m := range b.Modifiers {
		switch m {
		case "primary":
			mods = append(mods, "Mod")
		case primary:
			mods = append(mods, "Mod")
		case "control":
			mods = append(mods, "Control")
		case "meta":
			mods = append(mods, "Meta")
		case "shift":
			mods = append(mods, "Shift")
		case "alt":
			mods = append(mods, "Alt")
		default:
			mods = append(mods, m)
		}
	}
	if b.SecondCode != "" {
		key += " & " + PhysicalKey(b.SecondCode)
	}
	return strings.Join(append(mods, key), "+")
}

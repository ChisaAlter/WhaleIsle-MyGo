package markdown

import (
	"math"
	"strings"
	"sync"
	"whaleisle/internal/errcopy"

	"github.com/egoist/mygo/ui"
	"github.com/go-text/typesetting/segmenter"
	"whaleisle/internal/mathrender"
)

type mathImage struct {
	svg                  *ui.SVG
	width, height, depth float32
	err                  error
	ready                bool
}

type mathViewState struct {
	mu           sync.Mutex
	images       map[mathFormula]mathImage
	revision     uint64
	layout       mathLayout
	layoutReady  bool
	lastRevision uint64
	lastHash     uint64
	lastWidth    float32
	lastLabel    string
	width        float32
}

type mathWidthCache struct {
	mu     sync.Mutex
	widths map[mathFormula]float32
}

const mathWidthCacheLimit = 256

var resolvedMathWidths = mathWidthCache{}

func recordResolvedMathWidth(formula mathFormula, widthEm float32) {
	if widthEm <= 0 {
		return
	}
	resolvedMathWidths.mu.Lock()
	defer resolvedMathWidths.mu.Unlock()
	if resolvedMathWidths.widths == nil {
		resolvedMathWidths.widths = map[mathFormula]float32{}
	}
	if _, exists := resolvedMathWidths.widths[formula]; !exists && len(resolvedMathWidths.widths) >= mathWidthCacheLimit {
		clear(resolvedMathWidths.widths)
	}
	resolvedMathWidths.widths[formula] = widthEm
}

func resolvedMathWidth(formula mathFormula) (float32, bool) {
	resolvedMathWidths.mu.Lock()
	defer resolvedMathWidths.mu.Unlock()
	w, ok := resolvedMathWidths.widths[formula]
	return w, ok
}

const (
	mathFNVOffset64 uint64 = 14695981039346656037
	mathFNVPrime64  uint64 = 1099511628211
)

func mathHashU64(h, v uint64) uint64 {
	for i := 0; i < 8; i++ {
		h ^= uint64(byte(v))
		h *= mathFNVPrime64
		v >>= 8
	}
	return h
}

func mathHashStr(h uint64, s string) uint64 {
	h = mathHashU64(h, uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= mathFNVPrime64
	}
	return h
}

func mathHashBool(h uint64, b bool) uint64 {
	if b {
		h ^= 1
	}
	return h * mathFNVPrime64
}

func mathHashColor(h uint64, col ui.Color) uint64 {
	return mathHashU64(h, uint64(col.R)|uint64(col.G)<<8|uint64(col.B)<<16|uint64(col.A)<<24)
}

func mathSpansHash(spans []ui.Span, st Style, targets map[int]string, offset int) uint64 {
	h := mathFNVOffset64
	h = mathHashU64(h, uint64(offset))
	h = mathHashU64(h, uint64(math.Float32bits(st.FontSize)))
	h = mathHashU64(h, uint64(math.Float32bits(st.lineHeight)))
	h = mathHashU64(h, uint64(st.textAlign))
	h = mathHashStr(h, proseFont(st))
	h = mathHashColor(h, st.FG)
	h = mathHashU64(h, uint64(len(spans)))
	for i, sp := range spans {
		h = mathHashStr(h, sp.Text)
		h = mathHashStr(h, sp.Font)
		h = mathHashU64(h, uint64(math.Float32bits(sp.Size)))
		h = mathHashU64(h, uint64(sp.Weight))
		h = mathHashBool(h, sp.Italic)
		h = mathHashStr(h, sp.Features)
		h = mathHashColor(h, sp.Color)
		h = mathHashBool(h, sp.Underline)
		h = mathHashBool(h, sp.Strikethrough)
		h = mathHashColor(h, sp.Background)
		if t, ok := targets[offset+i]; ok {
			h = mathHashBool(h, true)
			h = mathHashStr(h, t)
		} else {
			h = mathHashBool(h, false)
		}
		if u, ok := st.urlTargets[offset+i]; ok {
			h = mathHashBool(h, true)
			h = mathHashStr(h, u)
		} else {
			h = mathHashBool(h, false)
		}
		if f, ok := st.maths[offset+i]; ok {
			h = mathHashBool(h, true)
			h = mathHashStr(h, f.TeX)
			h = mathHashStr(h, f.Raw)
			h = mathHashBool(h, f.Display)
		} else {
			h = mathHashBool(h, false)
		}
	}
	return h
}

func (s *mathViewState) request(formula mathFormula, services ui.Services) {
	s.mu.Lock()
	if s.images == nil {
		s.images = map[mathFormula]mathImage{}
	}
	if _, exists := s.images[formula]; exists || len(s.images) >= 64 {
		s.mu.Unlock()
		return
	}
	s.images[formula] = mathImage{}
	s.mu.Unlock()
	mathrender.RenderAsync(
		mathrender.Formula{TeX: formula.TeX, Display: formula.Display},
		mathrender.DefaultAsyncTimeout,
		func(result mathrender.Result, err error) {
			image := mathImage{ready: true, err: err}
			if err == nil {
				image.svg, image.err = ui.ParseSVG([]byte(result.SVG))
				image.width, image.height, image.depth = float32(result.WidthEm), float32(result.HeightEm), float32(result.DepthEm)
				if image.err == nil && image.svg != nil {
					recordResolvedMathWidth(formula, image.width)
				}
			}
			s.mu.Lock()
			s.images[formula] = image
			s.revision++
			s.mu.Unlock()
			services.Invalidate()
		},
	)
}

func viewMathSpans(c *ui.Context, st Style, spans []ui.Span, targets map[int]string, offset int) {
	root := ui.Box(c).FillWidth().MinWidth(0)
	state := ui.Local(root, "offline-math", func() mathViewState { return mathViewState{width: 320} })
	services := c.Services()
	for index, formula := range st.maths {
		if index >= offset && index < offset+len(spans) {
			state.request(formula, services)
		}
	}
	state.mu.Lock()
	revision := state.revision
	state.mu.Unlock()
	width := state.width
	if previous := root.Bounds().W; previous > 0 {
		width = previous
	}
	hash := mathSpansHash(spans, st, targets, offset)
	if !state.layoutReady || state.lastHash != hash || state.lastWidth != width || state.lastRevision != revision {
		state.mu.Lock()
		images := make(map[mathFormula]mathImage, len(state.images))
		for key, image := range state.images {
			images[key] = image
		}
		revision = state.revision
		state.mu.Unlock()
		atoms := mathAtoms(spans, st, targets, offset, images, width)
		lineHeight := st.FontSize * 1.25
		if st.lineHeight > 0 {
			lineHeight = st.lineHeight
		}
		state.layout = layoutMathAtoms(atoms, width, lineHeight, st.textAlign)
		var label strings.Builder
		for _, span := range spans {
			label.WriteString(span.Text)
		}
		state.lastLabel = label.String()
		state.layoutReady = true
		state.lastHash, state.lastWidth, state.lastRevision = hash, width, revision
	}
	layout := state.layout
	root.Height(layout.height).Role(ui.RoleText).Label(state.lastLabel).Draw(func(p *ui.Painter, bounds ui.Rect) {
		if math.Abs(float64(bounds.W-state.width)) > .5 && bounds.W > 0 {
			state.width = bounds.W
			services.Invalidate()
		}
		for _, item := range layout.items {
			r := item.rect
			r.X, r.Y = r.X+bounds.X, r.Y+bounds.Y
			if item.atom.svg != nil {
				p.Icon(item.atom.svg, r, item.atom.color)
			} else if item.atom.text != nil {
				p.TextLayout(item.atom.text, r.X, r.Y, item.atom.color)
			}
		}
	}).Children(func() {
		for _, item := range layout.items {
			if item.atom.target == "" && item.atom.url == "" && item.atom.label == "" {
				continue
			}
			r := item.rect
			el := ui.Box(c).Absolute().Left(r.X).Top(r.Y).Width(r.W).Height(r.H).Tooltip(item.atom.label)
			if item.atom.target != "" && st.OnOpenFile != nil {
				el = el.Cursor(ui.CursorPointer).Focusable().Role(ui.RoleLink).Label(item.atom.target)
				if el.Clicked() || el.Shortcut(0, ui.KeyEnter) || el.Shortcut(0, ui.KeySpace) {
					st.OnOpenFile(item.atom.target)
				}
			} else if item.atom.url != "" && st.OnOpenURL != nil {
				el = el.Cursor(ui.CursorPointer).Focusable().Role(ui.RoleLink).Label(item.atom.label).Tooltip(item.atom.url)
				if externalURLActivated(el) {
					st.OnOpenURL(item.atom.url)
				}
			}
		}
	})
}

func mathAtoms(spans []ui.Span, st Style, targets map[int]string, offset int, images map[mathFormula]mathImage, width float32) []mathAtom {
	var atoms []mathAtom
	for index, span := range spans {
		formula, isMath := st.maths[offset+index]
		if isMath {
			href := st.urlTargets[offset+index]
			image := images[formula]
			if image.ready && image.err == nil && image.svg != nil {
				atoms = append(atoms, mathAtom{svg: image.svg, width: image.width * st.FontSize, ascent: (image.height - image.depth) * st.FontSize, descent: image.depth * st.FontSize, color: st.FG, label: formula.Raw, url: href, display: formula.Display})
				continue
			}
			label := "Rendering equation offline…"
			if _, exists := images[formula]; !exists && len(images) >= 64 {
				label = "Equation kept as TeX: per-view rendering budget reached"
			}
			if image.err != nil {
				label = "Equation kept as TeX: " + errcopy.Sentence(image.err)
			}
			start := len(atoms)
			atoms = appendTextAtoms(atoms, span, st, "", width)
			for i := start; i < len(atoms); i++ {
				atoms[i].label = label
				atoms[i].url = href
			}
			continue
		}
		start := len(atoms)
		atoms = appendTextAtoms(atoms, span, st, targets[offset+index], width)
		if href := st.urlTargets[offset+index]; href != "" {
			for i := start; i < len(atoms); i++ {
				atoms[i].url = href
				atoms[i].label = span.Text
			}
		}
	}
	return atoms
}

func appendTextAtoms(atoms []mathAtom, span ui.Span, st Style, target string, width float32) []mathAtom {
	font := ui.Font{Family: span.Font, Size: span.Size, Weight: span.Weight, Italic: span.Italic, Features: span.Features}
	if font.Family == "" {
		font.Family = proseFont(st)
	}
	if font.Size <= 0 {
		font.Size = st.FontSize
	}
	metrics := font.Metrics()
	appendPart := func(value string) {
		part := span
		part.Text = value
		shaped := ui.ShapeRichText([]ui.Span{part}, font, 0)
		w, h := shaped.Size()
		ascent := (h-metrics.Ascent-metrics.Descent)/2 + metrics.Ascent
		atoms = append(atoms, mathAtom{text: shaped, width: w, ascent: ascent, descent: h - ascent, color: st.FG, target: target, label: target})
	}
	lines := strings.Split(span.Text, "\n")
	for index, line := range lines {
		if index > 0 {
			atoms = append(atoms, mathAtom{newline: true})
		}
		var breaks segmenter.Segmenter
		breaks.Init([]rune(line))
		iterator := breaks.LineIterator()
		for iterator.Next() {
			value := string(iterator.Line().Text)
			part := span
			part.Text = value
			w, _ := ui.ShapeRichText([]ui.Span{part}, font, 0).Size()
			if w <= width {
				appendPart(value)
				continue
			}
			// Emergency wrapping respects grapheme clusters, including emoji and
			// combining marks; normal opportunities follow Unicode line breaking.
			var graphemes segmenter.Segmenter
			graphemes.Init([]rune(value))
			it := graphemes.GraphemeIterator()
			for it.Next() {
				appendPart(string(it.Grapheme().Text))
			}
		}
	}
	return atoms
}

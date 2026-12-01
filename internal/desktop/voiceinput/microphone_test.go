package voiceinput

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"whaleisle/internal/desktop/voicecapture"
)

type fakePreview struct {
	level atomic.Uint64
	errMu sync.Mutex
	err   error
}

func (p *fakePreview) Level() float64 { return math.Float64frombits(p.level.Load()) }
func (p *fakePreview) Err() error {
	p.errMu.Lock()
	defer p.errMu.Unlock()
	return p.err
}
func (p *fakePreview) Cancel() {}

func TestMicrophoneViewClonesDevicesAndReadsPreviewLockFree(t *testing.T) {
	initial := voicecapture.Device{ID: "mic-1", Label: "Desk Mic"}
	m := NewMicrophone(initial, nil, nil)
	v0 := m.View()
	if v0.Selected != initial {
		t.Fatalf("initial View().Selected = %+v, want %+v", v0.Selected, initial)
	}

	preview := &fakePreview{}
	preview.level.Store(math.Float64bits(0.5))
	m.mu.Lock()
	m.state.Devices = []voicecapture.Device{initial, {ID: "mic-2", Label: "Headset"}}
	m.preview = preview
	m.publishLocked()
	m.mu.Unlock()

	v1 := m.View()
	if len(v1.Devices) != 2 || v1.Level <= 0 || v1.Error != "" {
		t.Fatalf("unexpected View() with live preview: %+v", v1)
	}
	// Mutating returned slice must not mutate published state.
	v1.Devices[0].Label = "mutated"
	if got := m.View().Devices[0].Label; got != "Desk Mic" {
		t.Fatalf("caller slice mutation leaked: got %q", got)
	}

	preview.errMu.Lock()
	preview.err = errors.New("device unplugged")
	preview.errMu.Unlock()
	if got := m.View().Error; got != "device unplugged" {
		t.Fatalf("preview error = %q, want %q", got, "device unplugged")
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = m.View()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 100; j++ {
			preview.level.Store(math.Float64bits(0.25))
			m.mu.Lock()
			m.state.Loading = j%2 == 0
			m.publishLocked()
			m.mu.Unlock()
		}
	}()
	wg.Wait()
}

package main

import (
	"reflect"
	"sync"
	"time"
)

// backgroundProbe answers a file-system question from its last result and
// refreshes it off the UI thread once stale, so a render pass never waits on
// the file system (a busy on-access scanner can hold a single stat or PATH
// lookup for many milliseconds). Only the first question for a key is answered
// synchronously. changed runs, off the UI thread, when a refresh differs.
type backgroundProbe[V any] struct {
	mu    sync.Mutex
	key   string
	value V
	known bool
	at    time.Time
	// gen advances each time the answer is set by anything but a refresh (put, or
	// the synchronous first question for a key). A refresh keeps the generation it
	// started under and drops its result if that has moved, so a probe that began
	// before a fresher read cannot put the older answer back.
	gen     uint64
	seq     uint64
	obs     uint64
	probing bool
}

func (p *backgroundProbe[V]) nextLocalSeq() uint64 {
	p.mu.Lock()
	p.seq++
	seq := p.seq
	p.mu.Unlock()
	return seq
}

// set records an answer and retires every refresh started before it. Caller
// holds p.mu.
func (p *backgroundProbe[V]) set(key string, v V) uint64 {
	p.key, p.value, p.known, p.at = key, v, true, time.Now()
	p.gen++
	p.seq++
	if p.seq > p.obs {
		p.obs = p.seq
	} else {
		p.obs++
	}
	return p.obs
}

// put records an answer read elsewhere, such as a fresh read an action needed.
func (p *backgroundProbe[V]) put(key string, v V) {
	p.mu.Lock()
	_ = p.set(key, v)
	p.mu.Unlock()
}

// refreshObserved executes probe and commits the observation only if no newer
// observation was issued or committed while the probe ran.
func (p *backgroundProbe[V]) refreshObserved(key string, probe func() (V, uint64)) (V, uint64, bool) {
	p.mu.Lock()
	p.gen++
	gen := p.gen
	p.mu.Unlock()

	v, seq := probe()

	p.mu.Lock()
	if p.gen != gen || seq == 0 || seq <= p.obs {
		p.mu.Unlock()
		return v, 0, false
	}
	p.key, p.value, p.known, p.at = key, v, true, time.Now()
	p.obs = seq
	p.mu.Unlock()
	return v, seq, true
}

func (p *backgroundProbe[V]) get(key string, maxAge time.Duration, probe func() V, changed func()) V {
	v, _, _ := p.getObserved(key, maxAge, func() (V, uint64) {
		return probe(), p.nextLocalSeq()
	}, func(_ V, _ uint64, valueChanged bool) {
		if valueChanged && changed != nil {
			changed()
		}
	})
	return v
}

func (p *backgroundProbe[V]) getObserved(key string, maxAge time.Duration, probe func() (V, uint64), observed func(v V, obs uint64, changed bool)) (V, uint64, bool) {
	p.mu.Lock()
	if !p.known || p.key != key {
		p.gen++
		gen := p.gen
		p.mu.Unlock()
		v, seq := probe()
		p.mu.Lock()
		fresh := false
		if p.gen == gen && seq > p.obs {
			p.key, p.value, p.known, p.at = key, v, true, time.Now()
			p.obs = seq
			fresh = true
		} else if p.known && p.key == key {
			// Another reader answered this key while the probe ran; theirs is newer.
			v = p.value
			seq = p.obs
		} else {
			seq = 0
		}
		p.mu.Unlock()
		return v, seq, fresh
	}
	if !p.probing && time.Since(p.at) >= maxAge {
		p.probing = true
		gen := p.gen
		go func() {
			v, seq := probe()
			p.mu.Lock()
			current := p.known && p.key == key && p.gen == gen && seq > p.obs
			differs := current && !reflect.DeepEqual(p.value, v)
			if current {
				p.value, p.at, p.obs = v, time.Now(), seq
			}
			p.probing = false
			p.mu.Unlock()
			if current && observed != nil {
				observed(v, seq, differs)
			}
		}()
	}
	v := p.value
	obs := p.obs
	p.mu.Unlock()
	return v, obs, false
}

package dsh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// ErrStreamEnd means the Host half-closed the logical stream cleanly.
var ErrStreamEnd = errors.New("dsh mux: stream end")

// ErrCarrierLost means the physical mux socket died.
var ErrCarrierLost = errors.New("dsh mux: carrier lost")

// carrierWriteTimeout caps one frame write on the shared socket.
const carrierWriteTimeout = 10 * time.Second

// muxDialRetries and muxDialBackoff pace the re-dials after a transient
// handshake failure (100, 200, 400 ms).
const (
	muxDialRetries = 3
	muxDialBackoff = 100 * time.Millisecond

	defaultMuxPingInterval = 15 * time.Second
	defaultMuxPingTimeout  = 5 * time.Second
)

// Mux is one physical WebSocket that carries many logical Remote streams.
// A client-side Ping watchdog detects silent half-open blackholes and tears
// down the carrier so OnCarrierLost / MaintainMux can recover.
type Mux struct {
	Endpoint Endpoint
	HTTP     *http.Client

	// DialTimeout caps the WebSocket handshake. Zero uses 15s.
	DialTimeout time.Duration
	// PingInterval and PingTimeout configure client WebSocket Ping liveness
	// checks. Zero uses 15s / 5s defaults; negative PingInterval disables pinging.
	PingInterval time.Duration
	PingTimeout  time.Duration
	// OnCarrierLost is invoked once when the physical socket dies (optional).
	OnCarrierLost    func(error)
	maintainMu       sync.Mutex
	maintainer       *muxMaintainer
	networkKnown     bool // guarded by maintainMu; unknown never means offline
	networkAvailable bool
	networkRevision  uint64

	mu      sync.Mutex
	conn    *websocket.Conn
	streams map[string]*logicalStream
	writeMu sync.Mutex
	closed  bool
	done    chan struct{}
	readErr error
}

// ErrStreamOverflow means this client dropped one logical stream whose inbox
// filled faster than its reader drained it. Only that stream ends; the
// carrier and its other streams continue, and the owner may re-subscribe.
var ErrStreamOverflow = errors.New("dsh mux: stream inbox overflow")

// streamInboxFrames bounds the frames one logical stream may queue.
// Queues start small and grow on demand up to streamInboxFrames to avoid
// allocating 256 KiB per short-lived or low-volume stream.
const (
	streamInboxInitial = 16
	streamInboxFrames  = 4096
)

type frameQueue struct {
	mu     sync.Mutex
	buf    []ServerFrame
	head   int
	count  int
	notify chan struct{}
}

func newFrameQueue() *frameQueue {
	return &frameQueue{notify: make(chan struct{}, 1)}
}

func (q *frameQueue) push(frame ServerFrame) bool {
	q.mu.Lock()
	if q.count >= streamInboxFrames {
		q.mu.Unlock()
		return false
	}
	if q.count == len(q.buf) {
		newCap := len(q.buf) * 2
		if newCap < streamInboxInitial {
			newCap = streamInboxInitial
		}
		if newCap > streamInboxFrames {
			newCap = streamInboxFrames
		}
		grown := make([]ServerFrame, newCap)
		if q.count > 0 {
			n := copy(grown, q.buf[q.head:])
			copy(grown[n:], q.buf[:q.head])
		}
		q.buf = grown
		q.head = 0
	}
	tail := (q.head + q.count) % len(q.buf)
	q.buf[tail] = frame
	q.count++
	select {
	case q.notify <- struct{}{}:
	default:
	}
	q.mu.Unlock()
	return true
}

func (q *frameQueue) pop() (ServerFrame, bool) {
	q.mu.Lock()
	if q.count == 0 {
		q.mu.Unlock()
		return ServerFrame{}, false
	}
	frame := q.buf[q.head]
	q.buf[q.head] = ServerFrame{}
	q.head = (q.head + 1) % len(q.buf)
	q.count--
	if q.count > 0 {
		select {
		case q.notify <- struct{}{}:
		default:
		}
	}
	q.mu.Unlock()
	return frame, true
}

func (q *frameQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.count
}

type logicalStream struct {
	inbox    *frameQueue
	inboxBuf frameQueue
	overflow chan struct{} // closed once when the read loop drops the stream
}

// Stream is one open logical Remote stream on a Mux.
type Stream struct {
	mux        *Mux
	conn       *websocket.Conn
	done       <-chan struct{}
	id         string
	inbox      *frameQueue
	overflow   <-chan struct{}
	cancel     context.CancelFunc
	streamDone chan struct{}
	cancelDone chan struct{}
	finishOnce sync.Once
	cancelOnce sync.Once
	opened     bool
	terminal   atomic.Bool
}

// Dial connects the physical mux socket. Cookie is sent; Origin is omitted.
func (m *Mux) Dial(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("dsh mux: closed")
	}
	if m.conn != nil {
		return nil
	}
	timeout := m.DialTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u, err := muxURL(m.Endpoint.Origin)
	if err != nil {
		return err
	}
	header := http.Header{}
	if m.Endpoint.Cookie != "" {
		header.Set("Cookie", m.Endpoint.Cookie)
	}
	opts := &websocket.DialOptions{
		HTTPClient: m.http(),
		HTTPHeader: header,
	}
	conn, _, err := websocket.Dial(dialCtx, u, opts)
	// The Host registers the mux route a moment after it prints its ready
	// line; an upgrade that lands first is a socket reset. Retry those quickly
	// here rather than reporting a lost carrier for a route still appearing.
	for attempt := 0; err != nil && attempt < muxDialRetries && temporaryTransport(err) && dialCtx.Err() == nil; attempt++ {
		if sleepCtx(dialCtx, muxDialBackoff<<attempt) != nil {
			break
		}
		conn, _, err = websocket.Dial(dialCtx, u, opts)
	}
	if err != nil {
		return fmt.Errorf("dsh mux: dial: %w", err)
	}
	conn.SetReadLimit(128 << 20)
	m.conn = conn
	m.streams = make(map[string]*logicalStream)
	m.done = make(chan struct{})
	m.readErr = nil
	loopCtx, loopCancel := context.WithCancel(context.Background())
	go m.readLoop(conn, m.done, loopCancel)
	go m.pingLoop(loopCtx, conn)
	return nil
}

// Reset clears a Close() so Dial can be used again (reconnect loops).
func (m *Mux) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = false
	m.conn = nil
	m.readErr = nil
	m.streams = nil
	m.done = nil
}

// Close tears down the physical socket and fails every open stream.
func (m *Mux) Close() error {
	return m.closeCarrier(false)
}

func (m *Mux) closeCarrier(immediate bool) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	conn := m.conn
	m.conn = nil
	m.streams = make(map[string]*logicalStream)
	done := m.done
	m.mu.Unlock()
	if conn != nil {
		if immediate {
			_ = conn.CloseNow()
		} else {
			_ = conn.Close(websocket.StatusNormalClosure, "closed")
		}
	}
	if done != nil {
		<-done
	}
	return nil
}

// Open starts one logical stream. Drain Recv until ErrStreamEnd or error;
// Cancel aborts early.
func (m *Mux) Open(ctx context.Context, endpoint string, payload any) (*Stream, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("dsh mux: empty endpoint")
	}
	raw, err := marshalPayload(payload)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, fmt.Errorf("dsh mux: not connected")
	}
	if m.conn == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: not connected", ErrCarrierLost)
	}
	id := newID()
	ls := &logicalStream{overflow: make(chan struct{})}
	ls.inboxBuf.notify = make(chan struct{}, 1)
	ls.inbox = &ls.inboxBuf
	m.streams[id] = ls
	conn := m.conn
	done := m.done
	m.mu.Unlock()

	frame := ClientFrame{
		Type:     FrameOpen,
		StreamID: id,
		Endpoint: endpoint,
		Payload:  raw,
	}
	if err := frame.Validate(); err != nil {
		m.removeStream(id)
		return nil, err
	}
	if err := m.send(ctx, conn, frame); err != nil {
		m.removeStream(id)
		if ctx.Err() == nil && !m.isClosed() {
			return nil, fmt.Errorf("%w: %v", ErrCarrierLost, err)
		}
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	s := &Stream{
		mux:        m,
		conn:       conn,
		done:       done,
		id:         id,
		inbox:      ls.inbox,
		overflow:   ls.overflow,
		cancel:     cancel,
		streamDone: make(chan struct{}),
		cancelDone: make(chan struct{}),
		opened:     true,
	}
	go func() {
		select {
		case <-streamCtx.Done():
			s.sendCancel()
		case <-s.streamDone:
		case <-done:
		}
	}()
	return s, nil
}

// Recv returns the next downlink value, ErrStreamEnd, or a stream/carrier error.
func (s *Stream) Recv(ctx context.Context) (json.RawMessage, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case <-s.overflow:
			return nil, s.overflowFailure()
		default:
		}
		if frame, ok := s.inbox.pop(); ok {
			return s.handleFrame(frame)
		}
		select {
		case <-s.done:
			return s.queuedOrCarrierFailure()
		default:
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.inbox.notify:
			if frame, ok := s.inbox.pop(); ok {
				return s.handleFrame(frame)
			}
		case <-s.overflow:
			return nil, s.overflowFailure()
		case <-s.cancelDone:
			if frame, ok := s.inbox.pop(); ok {
				return s.handleFrame(frame)
			}
			return nil, context.Canceled
		case <-s.done:
			return s.queuedOrCarrierFailure()
		}
	}
}

// queuedOrCarrierFailure hands back a frame the read loop delivered before the
// carrier died. Discarding it loses Host data the caller never saw, such as the
// follow snapshot whose loss leaves the session reconnecting with no history.
func (s *Stream) queuedOrCarrierFailure() (json.RawMessage, error) {
	if frame, ok := s.inbox.pop(); ok {
		return s.handleFrame(frame)
	}
	return nil, s.carrierFailure()
}

// overflowFailure ends a stream the read loop dropped. Frames still queued
// precede a gap, so the caller re-subscribes instead of folding them.
func (s *Stream) overflowFailure() error {
	s.finish()
	return fmt.Errorf("%w: stream %s", ErrStreamOverflow, s.id)
}

func (s *Stream) finish() {
	s.terminal.Store(true)
	s.finishOnce.Do(func() {
		if s.streamDone != nil {
			close(s.streamDone)
		}
		if s.cancel != nil {
			s.cancel()
		}
	})
}

func (s *Stream) carrierFailure() error {
	s.finish()
	s.mux.mu.Lock()
	var err error
	if s.mux.done == s.done {
		err = s.mux.readErr
	}
	s.mux.mu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCarrierLost, err)
	}
	return ErrCarrierLost
}

func (s *Stream) handleFrame(frame ServerFrame) (json.RawMessage, error) {
	switch frame.Type {
	case FrameItem:
		return frame.Value, nil
	case FrameEnd:
		s.finish()
		s.mux.removeStream(s.id)
		return nil, ErrStreamEnd
	case FrameError:
		s.finish()
		s.mux.removeStream(s.id)
		if frame.Error != nil {
			return nil, frame.Error
		}
		return nil, fmt.Errorf("dsh mux: stream error")
	default:
		return nil, fmt.Errorf("dsh mux: unexpected frame %q", frame.Type)
	}
}

// SendItem pushes one uplink item.
func (s *Stream) SendItem(ctx context.Context, value any) error {
	raw, err := marshalPayload(value)
	if err != nil {
		return err
	}
	return s.send(ctx, ClientFrame{Type: FrameItem, StreamID: s.id, Value: raw})
}

// End half-closes the uplink.
func (s *Stream) End(ctx context.Context) error {
	return s.send(ctx, ClientFrame{Type: FrameEnd, StreamID: s.id})
}

// Cancel aborts the logical stream on the Host.
func (s *Stream) Cancel() {
	s.cancel()
}

func (s *Stream) sendCancel() {
	if !s.opened || s.terminal.Swap(true) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.send(ctx, ClientFrame{Type: FrameCancel, StreamID: s.id})
	s.mux.removeStream(s.id)
	s.cancelOnce.Do(func() {
		if s.cancelDone != nil {
			close(s.cancelDone)
		}
	})
}

func (s *Stream) send(ctx context.Context, frame ClientFrame) error {
	s.mux.mu.Lock()
	current := !s.mux.closed && s.mux.conn == s.conn && s.mux.done == s.done
	s.mux.mu.Unlock()
	if !current {
		return ErrCarrierLost
	}
	return s.mux.send(ctx, s.conn, frame)
}

func (m *Mux) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *Mux) http() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return defaultHTTPClient
}

func (m *Mux) pingLoop(ctx context.Context, conn *websocket.Conn) {
	if conn == nil {
		return
	}
	interval := m.PingInterval
	if interval < 0 {
		return
	}
	if interval == 0 {
		interval = defaultMuxPingInterval
	}
	timeout := m.PingTimeout
	if timeout <= 0 {
		timeout = defaultMuxPingTimeout
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, timeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					_ = conn.CloseNow()
				}
				return
			}
		}
	}
}

func (m *Mux) readLoop(conn *websocket.Conn, done chan struct{}, cancelLoop context.CancelFunc) {
	var closeDone sync.Once
	finishDone := func() {
		if cancelLoop != nil {
			cancelLoop()
		}
		if done != nil {
			closeDone.Do(func() { close(done) })
		}
	}
	defer finishDone()
	if conn == nil {
		return
	}
	notifyLost := func(err error) {
		_ = conn.CloseNow()
		cb := m.retireCarrier(conn, done, err)
		finishDone()
		if cb != nil {
			cb(err)
		}
	}
	for {
		var frame ServerFrame
		err := wsjson.Read(context.Background(), conn, &frame)
		if err != nil {
			notifyLost(err)
			return
		}
		if err := frame.Validate(); err != nil {
			notifyLost(err)
			return
		}
		m.mu.Lock()
		if m.closed || m.conn != conn || m.done != done {
			m.mu.Unlock()
			return
		}
		ls := m.streams[frame.StreamID]
		m.mu.Unlock()
		if ls == nil {
			continue
		}
		if !ls.inbox.push(frame) {
			// A full inbox is one slow reader, not a broken socket: drop only
			// this stream, tell the Host to stop sending it, and keep the
			// carrier for every other stream.
			m.dropOverflowedStream(conn, done, frame.StreamID, ls)
		}
	}
}

// Only the socket owning this read loop may retire its carrier or notify the
// maintainer. A late failure from an old loop cannot change a newer Dial.
func (m *Mux) carrierLost(conn *websocket.Conn, done chan struct{}, err error) {
	if cb := m.retireCarrier(conn, done, err); cb != nil {
		cb(err)
	}
}

func (m *Mux) retireCarrier(conn *websocket.Conn, done chan struct{}, err error) func(error) {
	m.mu.Lock()
	if m.closed || m.conn != conn || m.done != done {
		m.mu.Unlock()
		return nil
	}
	m.readErr = err
	m.conn = nil
	m.streams = make(map[string]*logicalStream)
	cb := m.OnCarrierLost
	m.mu.Unlock()
	return cb
}

func (m *Mux) removeStream(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.streams, id)
}

var frameBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 256)
		return &b
	},
}

func appendJSONASCIIOrFallback(dst []byte, s string) ([]byte, bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return dst, false
		}
	}
	dst = append(dst, '"')
	dst = append(dst, s...)
	dst = append(dst, '"')
	return dst, true
}

func appendCompactRaw(dst []byte, raw json.RawMessage) ([]byte, bool) {
	if !json.Valid(raw) {
		return dst, false
	}
	if bytes.IndexAny(raw, " \t\r\n") < 0 {
		return append(dst, raw...), true
	}
	var cb bytes.Buffer
	cb.Grow(len(raw))
	if json.Compact(&cb, raw) != nil {
		return dst, false
	}
	return append(dst, cb.Bytes()...), true
}

func marshalClientFrameFast(buf []byte, f ClientFrame) ([]byte, bool) {
	buf = append(buf, `{"type":`...)
	var ok bool
	buf, ok = appendJSONASCIIOrFallback(buf, f.Type)
	if !ok {
		return nil, false
	}
	buf = append(buf, `,"streamId":`...)
	buf, ok = appendJSONASCIIOrFallback(buf, f.StreamID)
	if !ok {
		return nil, false
	}
	if f.Endpoint != "" {
		buf = append(buf, `,"endpoint":`...)
		buf, ok = appendJSONASCIIOrFallback(buf, f.Endpoint)
		if !ok {
			return nil, false
		}
	}
	if len(f.Payload) > 0 {
		buf = append(buf, `,"payload":`...)
		buf, ok = appendCompactRaw(buf, f.Payload)
		if !ok {
			return nil, false
		}
	}
	if len(f.Value) > 0 {
		buf = append(buf, `,"value":`...)
		buf, ok = appendCompactRaw(buf, f.Value)
		if !ok {
			return nil, false
		}
	}
	buf = append(buf, '}')
	return buf, true
}

func (m *Mux) send(ctx context.Context, conn *websocket.Conn, frame ClientFrame) error {
	if err := frame.Validate(); err != nil {
		return err
	}
	bp := frameBufPool.Get().(*[]byte)
	buf, fastOK := marshalClientFrameFast((*bp)[:0], frame)
	if !fastOK {
		*bp = (*bp)[:0]
		frameBufPool.Put(bp)
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	// A frame write must never inherit the cancelling context of one stream:
	// the websocket library closes the whole connection when a write's context
	// ends, which would kill every other stream on this carrier, their pending
	// cancel frames included.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), carrierWriteTimeout)
	defer cancel()
	if fastOK {
		err := conn.Write(writeCtx, websocket.MessageText, buf)
		if cap(buf) <= 64*1024 {
			*bp = buf[:0]
			frameBufPool.Put(bp)
		}
		return err
	}
	return wsjson.Write(writeCtx, conn, frame)
}

func muxURL(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
		// ok
	default:
		return "", fmt.Errorf("dsh mux: unsupported origin scheme %q", u.Scheme)
	}
	u.Path = MuxPath
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func marshalPayload(payload any) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage(`{}`), nil
	}
	switch v := payload.(type) {
	case json.RawMessage:
		if len(v) == 0 {
			return json.RawMessage(`{}`), nil
		}
		return v, nil
	case []byte:
		if len(v) == 0 {
			return json.RawMessage(`{}`), nil
		}
		return json.RawMessage(v), nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
}

// dropOverflowedStream retires one logical stream whose inbox is full. The
// cancel frame is written off the read loop so a slow write never stalls the
// frames of other streams.
func (m *Mux) dropOverflowedStream(conn *websocket.Conn, done chan struct{}, id string, ls *logicalStream) {
	m.mu.Lock()
	current := !m.closed && m.conn == conn && m.done == done && m.streams[id] == ls
	if current {
		delete(m.streams, id)
	}
	m.mu.Unlock()
	if !current {
		return
	}
	close(ls.overflow)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.send(ctx, conn, ClientFrame{Type: FrameCancel, StreamID: id})
	}()
}

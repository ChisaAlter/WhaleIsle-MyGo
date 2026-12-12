package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestClientFrameValidate(t *testing.T) {
	if err := (ClientFrame{Type: FrameOpen, StreamID: "a", Endpoint: "$events"}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (ClientFrame{Type: FrameOpen, StreamID: "a"}).Validate(); err == nil {
		t.Fatal("expected error")
	}
	if err := (ServerFrame{Type: FrameError, StreamID: "a", Error: &StreamFailure{Code: "x", Message: "y"}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestMuxOpenItemEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != MuxPath {
			t.Fatalf("path %s", r.URL.Path)
		}
		if got := r.Header.Get("Cookie"); got != "dsh-auth=1" {
			t.Fatalf("cookie %q", got)
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		var open ClientFrame
		if err := wsjson.Read(r.Context(), c, &open); err != nil {
			t.Fatal(err)
		}
		if open.Type != FrameOpen || open.Endpoint != "session/follow" {
			t.Fatalf("open %#v", open)
		}
		_ = wsjson.Write(r.Context(), c, ServerFrame{
			Type:     FrameItem,
			StreamID: open.StreamID,
			Value:    json.RawMessage(`{"hello":1}`),
		})
		_ = wsjson.Write(r.Context(), c, ServerFrame{
			Type:     FrameEnd,
			StreamID: open.StreamID,
		})
		// Keep socket open briefly so client can finish.
		time.Sleep(50 * time.Millisecond)
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL, Cookie: "dsh-auth=1"}}
	ctx := context.Background()
	if err := mux.Dial(ctx); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	stream, err := mux.Open(ctx, "session/follow", map[string]any{"args": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := stream.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"hello":1}` {
		t.Fatalf("value %s", raw)
	}
	_, err = stream.Recv(ctx)
	if !errors.Is(err, ErrStreamEnd) {
		t.Fatalf("end = %v", err)
	}
}

func TestMuxStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var open ClientFrame
		_ = wsjson.Read(r.Context(), c, &open)
		_ = wsjson.Write(r.Context(), c, ServerFrame{
			Type:     FrameError,
			StreamID: open.StreamID,
			Error:    &StreamFailure{Code: "DENIED", Message: "nope", Details: json.RawMessage(`{}`)},
		})
		time.Sleep(50 * time.Millisecond)
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	ctx := context.Background()
	if err := mux.Dial(ctx); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	stream, err := mux.Open(ctx, "x/y", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = stream.Recv(ctx)
	var fail *StreamFailure
	if !errors.As(err, &fail) || fail.Code != "DENIED" {
		t.Fatalf("got %v", err)
	}
}

func TestFollowEventsWaterfallNext(t *testing.T) {
	var resultBody atomic.Value
	muxDone := make(chan struct{})
	resultDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == EventsResultPath && r.Method == http.MethodPost:
			body, rpcID := decodeEventResultRPC(t, r)
			resultBody.Store(body)
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": rpcID, "result": map[string]any{"ok": true}})
			close(resultDone)
		case r.URL.Path == MuxPath:
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			var open ClientFrame
			if err := wsjson.Read(r.Context(), c, &open); err != nil {
				return
			}
			if open.Endpoint != EventsEndpoint {
				t.Errorf("endpoint %s", open.Endpoint)
			}
			_ = wsjson.Write(r.Context(), c, ServerFrame{
				Type:     FrameItem,
				StreamID: open.StreamID,
				Value:    json.RawMessage(`{"type":"ready","clientId":"c1","host":{"home":"H"}}`),
			})
			_ = wsjson.Write(r.Context(), c, ServerFrame{
				Type:     FrameItem,
				StreamID: open.StreamID,
				Value:    json.RawMessage(`{"type":"emit","event":"ping","args":[]}`),
			})
			_ = wsjson.Write(r.Context(), c, ServerFrame{
				Type:     FrameItem,
				StreamID: open.StreamID,
				Value: json.RawMessage(
					`{"type":"waterfall","event":"approval/request","eventId":"e1","agentId":"a1","request":{"x":1}}`,
				),
			})
			<-resultDone
			_ = wsjson.Write(r.Context(), c, ServerFrame{
				Type:     FrameEnd,
				StreamID: open.StreamID,
			})
			close(muxDone)
			time.Sleep(100 * time.Millisecond)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{Endpoint: Endpoint{Origin: srv.URL}}
	mux := &Mux{Endpoint: client.Endpoint}
	var gotReady EventsReady
	var gotEmit EventsEmit
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := client.FollowEvents(ctx, mux, EventsFuncs{
		Ready: func(r EventsReady) { gotReady = r },
		Emit:  func(e EventsEmit) { gotEmit = e },
		// Waterfall nil → automatic next
	})
	if err != nil {
		t.Fatal(err)
	}
	<-muxDone
	if gotReady.ClientID != "c1" || gotReady.Host.Home != "H" {
		t.Fatalf("ready %#v", gotReady)
	}
	if gotEmit.Event != "ping" {
		t.Fatalf("emit %#v", gotEmit)
	}
	raw, _ := resultBody.Load().(EventResult)
	if raw.ClientID != "c1" || raw.EventID != "e1" || raw.Outcome.Kind != "next" {
		t.Fatalf("result %#v", raw)
	}
	_ = mux.Close()
}

func TestMuxURL(t *testing.T) {
	u, err := muxURL("http://127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "ws://127.0.0.1:9") || !strings.HasSuffix(u, MuxPath) {
		t.Fatalf("url %s", u)
	}
}

func TestEventResultNext(t *testing.T) {
	r := EventResultNext("c", "e")
	if r.Outcome.Kind != "next" || r.ClientID != "c" {
		t.Fatalf("%#v", r)
	}
}

func TestMuxStreamWatcherExitsOnFrameEnd(t *testing.T) {
	var cancelCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var open ClientFrame
		if err := wsjson.Read(r.Context(), c, &open); err != nil {
			return
		}
		_ = wsjson.Write(r.Context(), c, ServerFrame{
			Type:     FrameEnd,
			StreamID: open.StreamID,
		})
		for {
			var f ClientFrame
			if err := wsjson.Read(r.Context(), c, &f); err != nil {
				return
			}
			if f.Type == FrameCancel {
				cancelCount.Add(1)
			}
		}
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	if err := mux.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	stream, err := mux.Open(context.Background(), "session/follow", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(context.Background()); !errors.Is(err, ErrStreamEnd) {
		t.Fatalf("Recv = %v, want ErrStreamEnd", err)
	}
	select {
	case <-stream.streamDone:
	case <-time.After(time.Second):
		t.Fatal("streamDone was not closed after FrameEnd")
	}
	time.Sleep(30 * time.Millisecond)
	if n := cancelCount.Load(); n != 0 {
		t.Fatalf("unexpected FrameCancel count %d after normal FrameEnd", n)
	}
}

func TestMuxOnCarrierLostCanCloseWithoutDeadlock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.CloseNow()
	}))
	defer srv.Close()

	closedFromCB := make(chan struct{})
	var mux *Mux
	mux = &Mux{
		Endpoint: Endpoint{Origin: srv.URL},
		OnCarrierLost: func(error) {
			_ = mux.Close()
			close(closedFromCB)
		},
	}
	if err := mux.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closedFromCB:
	case <-time.After(3 * time.Second):
		t.Fatal("OnCarrierLost deadlocked calling mux.Close()")
	}
}

func TestMuxConcurrentRecvAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f ClientFrame
			if err := wsjson.Read(r.Context(), c, &f); err != nil {
				return
			}
			if f.Type == FrameOpen {
				_ = wsjson.Write(r.Context(), c, ServerFrame{Type: FrameEnd, StreamID: f.StreamID})
			}
		}
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	if err := mux.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	for range 25 {
		s, err := mux.Open(context.Background(), "session/follow", nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.Cancel()
		}()
		_, _ = s.Recv(context.Background())
		<-done
	}
}

func TestMuxCancelSurvivesStreamContextCancel(t *testing.T) {
	cancels := make(chan string, 4)
	paused := make(chan struct{})
	resume := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(64 << 20)
		for range 2 {
			var open ClientFrame
			if err := wsjson.Read(r.Context(), c, &open); err != nil {
				return
			}
		}
		close(paused)
		<-resume
		for {
			var f ClientFrame
			if err := wsjson.Read(r.Context(), c, &f); err != nil {
				return
			}
			if f.Type == FrameCancel {
				select {
				case cancels <- f.StreamID:
				default:
				}
			}
		}
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	if err := mux.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	watch, err := mux.Open(context.Background(), "account/watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	follow, err := mux.Open(context.Background(), "job/follow", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-paused

	// A write that is still in flight when its stream context is cancelled is the
	// shape that used to take the whole carrier down: the library keeps the
	// context armed for the length of the write and closes the socket when it ends.
	followCtx, followCancel := context.WithCancel(context.Background())
	defer followCancel()
	big := map[string]any{"blob": strings.Repeat("x", 4<<20)}
	writeDone := make(chan error, 1)
	go func() { writeDone <- follow.SendItem(followCtx, big) }()
	time.Sleep(100 * time.Millisecond)
	followCancel()
	time.Sleep(200 * time.Millisecond)
	close(resume)

	if err := <-writeDone; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("SendItem with a cancelled context = %v", err)
	}

	watch.Cancel()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case id := <-cancels:
			if id == watch.id {
				return
			}
		case <-deadline:
			t.Fatal("sibling cancel frame never reached the Host: one stream's cancelled context took the shared carrier down")
		}
	}
}

func TestMuxPingWatchdogDetectsBlackhole(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		// Never call c.Read: simulates a silent blackhole that stops answering Pings.
		<-release
	}))
	defer srv.Close()

	lost := make(chan error, 1)
	mux := &Mux{
		Endpoint:     Endpoint{Origin: srv.URL},
		PingInterval: 30 * time.Millisecond,
		PingTimeout:  60 * time.Millisecond,
		OnCarrierLost: func(err error) {
			select {
			case lost <- err:
			default:
			}
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := mux.Dial(ctx); err != nil {
		t.Fatal(err)
	}
	defer mux.Close()

	select {
	case err := <-lost:
		if err == nil {
			t.Fatal("expected non-nil carrier lost error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ping watchdog did not detect silent blackhole and trigger OnCarrierLost")
	}
}

func BenchmarkMuxOpen(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f ClientFrame
			if err := wsjson.Read(r.Context(), c, &f); err != nil {
				return
			}
			if f.Type == FrameOpen {
				_ = wsjson.Write(r.Context(), c, ServerFrame{Type: FrameEnd, StreamID: f.StreamID})
			}
		}
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	ctx := context.Background()
	if err := mux.Dial(ctx); err != nil {
		b.Fatal(err)
	}
	defer mux.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := mux.Open(ctx, "session/follow", nil)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = s.Recv(ctx)
	}
}

func TestMuxCloseDoesNotBlockDuringHangingDial(t *testing.T) {
	dialStarted := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(dialStarted) })
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	dialErr := make(chan error, 1)
	go func() {
		dialErr <- mux.Dial(context.Background())
	}()

	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("hanging dial never reached server")
	}

	start := time.Now()
	if err := mux.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Close blocked for %v during hanging dial", elapsed)
	}

	select {
	case err := <-dialErr:
		if err == nil || !strings.Contains(err.Error(), "dsh mux: closed") {
			t.Fatalf("Dial = %v, want dsh mux: closed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Dial did not abort after Close")
	}
}

func TestMuxResetDoesNotBlockDuringHangingDial(t *testing.T) {
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			close(firstStarted)
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		select {
		case <-c.CloseRead(r.Context()).Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	dialErr := make(chan error, 1)
	go func() {
		dialErr <- mux.Dial(context.Background())
	}()

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first dial never reached server")
	}

	start := time.Now()
	mux.Reset()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Reset blocked for %v during hanging dial", elapsed)
	}

	select {
	case err := <-dialErr:
		if err == nil {
			t.Fatal("first Dial succeeded after Reset, want error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first Dial did not abort after Reset")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := mux.Dial(ctx); err != nil {
		t.Fatalf("second Dial after Reset = %v", err)
	}
	_ = mux.Close()
}

func TestMuxOpenDoesNotBlockDuringHangingDial(t *testing.T) {
	dialStarted := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(dialStarted) })
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}}
	dialCtx, cancelDial := context.WithCancel(context.Background())
	dialErr := make(chan error, 1)
	go func() {
		dialErr <- mux.Dial(dialCtx)
	}()

	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("hanging dial never reached server")
	}

	start := time.Now()
	_, err := mux.Open(context.Background(), "session/follow", nil)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Open blocked for %v during hanging dial", elapsed)
	}
	if !errors.Is(err, ErrCarrierLost) {
		t.Fatalf("Open = %v, want ErrCarrierLost", err)
	}

	cancelDial()
	select {
	case <-dialErr:
	case <-time.After(2 * time.Second):
		t.Fatal("Dial did not exit after cancel")
	}
}

func TestMuxDialSingleFlightSharesHandshake(t *testing.T) {
	firstStarted := make(chan struct{})
	allowAccept := make(chan struct{})
	release := make(chan struct{})
	var handshakes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handshakes.Add(1) == 1 {
			close(firstStarted)
		}
		select {
		case <-allowAccept:
		case <-r.Context().Done():
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		select {
		case <-c.CloseRead(r.Context()).Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	defer mux.Close()

	const callers = 4
	errs := make(chan error, callers)
	go func() {
		errs <- mux.Dial(context.Background())
	}()

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("leader dial never reached server")
	}

	for range callers - 1 {
		go func() {
			errs <- mux.Dial(context.Background())
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(allowAccept)

	for range callers {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("Dial = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent Dial did not complete")
		}
	}
	if got := handshakes.Load(); got != 1 {
		t.Fatalf("handshakes = %d, want 1", got)
	}
}

func TestMuxDialWaiterCancelDoesNotAbortLeader(t *testing.T) {
	firstStarted := make(chan struct{})
	allowAccept := make(chan struct{})
	release := make(chan struct{})
	var handshakes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handshakes.Add(1) == 1 {
			close(firstStarted)
		}
		select {
		case <-allowAccept:
		case <-r.Context().Done():
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		select {
		case <-c.CloseRead(r.Context()).Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	defer mux.Close()

	leaderErr := make(chan error, 1)
	go func() {
		leaderErr <- mux.Dial(context.Background())
	}()
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("leader dial never reached server")
	}

	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiterErr := make(chan error, 1)
	go func() {
		waiterErr <- mux.Dial(waiterCtx)
	}()
	time.Sleep(20 * time.Millisecond)
	cancelWaiter()

	select {
	case err := <-waiterErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter Dial = %v, want context.Canceled", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("waiter Dial did not return after context cancel")
	}

	close(allowAccept)
	select {
	case err := <-leaderErr:
		if err != nil {
			t.Fatalf("leader Dial = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader Dial did not complete")
	}
	if got := handshakes.Load(); got != 1 {
		t.Fatalf("handshakes = %d, want 1", got)
	}
}

func TestMuxDialLeaderCancelAllowsWaiterToRetry(t *testing.T) {
	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var handshakes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handshakes.Add(1) == 1 {
			close(firstStarted)
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		select {
		case <-c.CloseRead(r.Context()).Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	defer mux.Close()

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		leaderErr <- mux.Dial(leaderCtx)
	}()
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("leader dial never reached server")
	}

	waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelWaiter()
	waiterErr := make(chan error, 1)
	go func() {
		waiterErr <- mux.Dial(waiterCtx)
	}()
	time.Sleep(25 * time.Millisecond)
	cancelLeader()

	select {
	case err := <-leaderErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leader Dial = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader Dial did not abort after cancel")
	}

	select {
	case err := <-waiterErr:
		if err != nil {
			t.Fatalf("waiter Dial = %v, want nil after retry", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter Dial did not retry and succeed")
	}
	if got := handshakes.Load(); got != 2 {
		t.Fatalf("handshakes = %d, want 2", got)
	}
}

func TestMuxCloseDuringDialCommitClosesOrphanSocket(t *testing.T) {
	inHandler := make(chan struct{})
	proceedAccept := make(chan struct{})
	accepted := make(chan struct{})
	serverReadErr := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(inHandler)
		<-proceedAccept
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			serverReadErr <- err
			return
		}
		defer c.CloseNow()
		close(accepted)
		_, _, err = c.Read(r.Context())
		serverReadErr <- err
	}))
	defer srv.Close()

	mux := &Mux{Endpoint: Endpoint{Origin: srv.URL}, PingInterval: -1}
	dialErr := make(chan error, 1)
	go func() {
		dialErr <- mux.Dial(context.Background())
	}()

	select {
	case <-inHandler:
	case <-time.After(2 * time.Second):
		t.Fatal("dial never reached server")
	}

	// Hold m.mu while the server completes the upgrade so websocket.Dial
	// returns a live conn and blocks before committing it.
	mux.mu.Lock()
	close(proceedAccept)
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		mux.mu.Unlock()
		t.Fatal("server never accepted websocket")
	}
	mux.closed = true
	mux.dialEpoch++
	mux.dialing = nil
	mux.mu.Unlock()

	select {
	case err := <-dialErr:
		if err == nil || !strings.Contains(err.Error(), "dsh mux: closed") {
			t.Fatalf("Dial = %v, want dsh mux: closed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Dial did not return after close during commit")
	}

	mux.mu.Lock()
	conn := mux.conn
	mux.mu.Unlock()
	if conn != nil {
		t.Fatal("mux.conn was installed on a closed mux")
	}

	select {
	case err := <-serverReadErr:
		if err == nil {
			t.Fatal("expected orphaned socket to be closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("orphaned websocket was not closed by CloseNow")
	}
}

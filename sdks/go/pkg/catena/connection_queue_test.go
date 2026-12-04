/*
 * Copyright 2026 Ross Video Ltd
 *
 * Redistribution and use in source and binary forms, with or without
 * modification, are permitted provided that the following conditions are met:
 *
 * 1. Redistributions of source code must retain the above copyright notice,
 * this list of conditions and the following disclaimer.
 *
 * 2. Redistributions in binary form must reproduce the above copyright notice,
 * this list of conditions and the following disclaimer in the documentation
 * and/or other materials provided with the distribution.
 *
 * 3. Neither the name of the copyright holder nor the names of its
 * contributors may be used to endorse or promote products derived from this
 * software without specific prior written permission.
 *
 * THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
 * AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
 * IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
 * ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE
 * LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
 * CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
 * SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
 * INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
 * CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
 * ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
 * POSSIBILITY OF SUCH DAMAGE.
 */

package catena

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

// manualClock is a connection-queue clock the sweeper can read while a test moves it forward.
type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newManualClock(now time.Time) *manualClock {
	return &manualClock{now: now}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// stopQueueOnCleanup shuts the queue down when the test ends. The sweeper
// goroutine starts once a connection has an expiry, so a test that sets one
// would otherwise leave it running. A connection the test still owns is force-closed
// after the short deadline.
func stopQueueOnCleanup(t *testing.T, cq connectionQueueInterface) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		cq.shutdown(ctx)
	})
}

// runConcurrently releases every function at the same moment and waits for all of them,
// failing the test if they have not all returned within 2 seconds.
func runConcurrently(t *testing.T, funcs ...func()) {
	t.Helper()

	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(len(funcs))
	done.Add(len(funcs))

	for _, fn := range funcs {
		go func(fn func()) {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}(fn)
	}

	ready.Wait()
	close(start)

	finished := make(chan struct{})
	go func() {
		done.Wait()
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent functions did not return")
	}
}

// waitForCleanup waits for every shutdown goroutine spawned by the sweep.
func waitForCleanup(t *testing.T, cq *connectionQueue) {
	t.Helper()

	finished := make(chan struct{})

	go func() {
		cq.expiryCleanupWg.Wait()
		close(finished)
	}()

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("expiry cleanup goroutines did not finish")
	}
}

func readState(cq *connectionQueue, conn *Connection) (ConnectionCloseReason, time.Time) {
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return conn.closeReason, conn.expiry
}

func TestNewConnectionQueue(t *testing.T) {
	cq := newConnectionQueue(10, nil)

	if cq == nil {
		t.Fatal("NewConnectionQueue returned nil")
	}
	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections, got %d", cq.connectionCount())
	}
}

// TestNewConnectionQueueWithOptions_InjectedClock verifies that registration compares the token
// expiry against the queue's injected clock rather than the wall clock.The clock is frozen, so
// "expired" and "valid" are decided by which side of the frozen time the token expiry falls on.
func TestNewConnectionQueueWithOptions_InjectedClock(t *testing.T) {
	frozenClock := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

	t.Run("accepts token that expires after the injected clock", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withClock(func() time.Time { return frozenClock })).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		owner := &stubTransport{tb: t}

		valid := HandlerContext{tokenExpiry: frozenClock.Add(time.Second)}
		conn, res := cq.registerOwnedConnection(owner, valid, nil)
		if res.Code != StatusCodeOk || conn == nil {
			t.Fatalf("injected clock should accept a token that expires after now, got conn=%v res=%v", conn, res)
		}
		if got := cq.getConnectionExpiry(conn); !got.Equal(valid.tokenExpiry) {
			t.Errorf("expiry = %v, want %v", got, valid.tokenExpiry)
		}
	})

	t.Run("rejects token expired before the injected clock", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withClock(func() time.Time { return frozenClock }))
		owner := &stubTransport{tb: t}

		expired := HandlerContext{tokenExpiry: frozenClock.Add(-time.Second)}
		conn, res := cq.registerOwnedConnection(owner, expired, nil)
		if res.Code != StatusCodeUnauthenticated || conn != nil {
			t.Fatalf("injected clock should reject an already-expired token, got conn=%v res=%v", conn, res)
		}
		if res.Error != "Token expired" {
			t.Errorf("error = %q, want %q", res.Error, "Token expired")
		}
		if cq.connectionCount() != 0 {
			t.Errorf("expected 0 connections after rejected expiry, got %d", cq.connectionCount())
		}
	})
}

// TestConnectionQueue_Options verifies that the functional options passed to
// newConnectionQueueWithOptions are applied, and that options left out keep
// their defaults. A sweep interval of 0 disables the background sweeper.
func TestConnectionQueue_Options(t *testing.T) {
	t.Run("applies clock, sweep interval, and grace period", func(t *testing.T) {
		frozen := time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC)
		grace := 250 * time.Millisecond
		cq := newConnectionQueueWithOptions(0, nil, withClock(func() time.Time { return frozen }), withExpirySweepInterval(0), withExpiryGracePeriod(grace)).(*connectionQueue)

		if !cq.now().Equal(frozen) {
			t.Errorf("clock = %v, want %v", cq.now(), frozen)
		}
		if cq.expirySweepInterval != 0 {
			t.Errorf("sweep interval = %v, want 0", cq.expirySweepInterval)
		}
		if cq.expiryGracePeriod != grace {
			t.Errorf("grace period = %v, want %v", cq.expiryGracePeriod, grace)
		}
	})

	// A nil option in the list is skipped and the options after it still apply.
	t.Run("ignores a nil option", func(t *testing.T) {
		grace := time.Millisecond
		cq := newConnectionQueueWithOptions(0, nil, nil, withExpirySweepInterval(0), withExpiryGracePeriod(grace)).(*connectionQueue)

		if cq.expirySweepInterval != 0 {
			t.Errorf("sweep interval = %v, want 0", cq.expirySweepInterval)
		}
		if cq.expiryGracePeriod != grace {
			t.Errorf("grace period = %v, want %v", cq.expiryGracePeriod, grace)
		}
	})

	// Registering a connection with an expiry would normally start the sweeper, but a zero interval turns it off.
	// Only the interval is set here so the grace period and max connections should be untouched
	t.Run("does not start the sweeper when the interval is zero", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(3, nil, withExpirySweepInterval(0)).(*connectionQueue)
		stopQueueOnCleanup(t, cq)

		_, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: time.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}

		cq.mu.Lock()
		started := cq.expirySweeperStarted
		cq.mu.Unlock()
		if started {
			t.Fatal("sweeper should not start when the sweep interval is zero")
		}
		if cq.expiryGracePeriod != defaultExpiryGracePeriod {
			t.Errorf("grace period = %v, want default %v", cq.expiryGracePeriod, defaultExpiryGracePeriod)
		}
		if cq.maxConnections != 3 {
			t.Errorf("max connections = %d, want 3", cq.maxConnections)
		}
	})
}

func TestConnectionQueue_RegisterDeregister(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	conn, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res.Code != StatusCodeOk {
		t.Fatalf("RegisterConnection returned error: %v", res)
	}
	if conn == nil {
		t.Fatal("RegisterConnection returned nil connection")
	}
	if conn.ID <= 0 {
		t.Fatal("RegisterConnection returned non-positive ID")
	}
	if conn.Updates == nil {
		t.Error("connection updates channel should be initialized")
	}
	if conn.Done == nil {
		t.Error("connection done channel should be initialized")
	}
	if cq.connectionCount() != 1 {
		t.Errorf("expected 1 connection, got %d", cq.connectionCount())
	}

	cq.deregisterConnection(conn.ID)
	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections after deregister, got %d", cq.connectionCount())
	}
}

func TestConnectionQueue_RegisterConnection_InitialUpdate(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	initialUpdate := &protos.PushUpdates{
		Slot: 0,
		Kind: &protos.PushUpdates_Value{
			Value: &protos.PushUpdates_PushValue{
				Oid: "initial/param",
			},
		},
	}

	conn, res := cq.registerOwnedConnection(owner, HandlerContext{}, initialUpdate)
	if res.Code != StatusCodeOk {
		t.Fatalf("RegisterConnection returned error: %v", res)
	}
	if conn == nil {
		t.Fatal("RegisterConnection returned nil connection")
	}
	if conn.ID <= 0 {
		t.Fatal("RegisterConnection returned non-positive ID")
	}

	select {
	case received := <-conn.Updates:
		pv, ok := received.Kind.(*protos.PushUpdates_Value)
		if !ok || pv.Value.GetOid() != "initial/param" {
			t.Errorf("expected OID 'initial/param' in initial update")
		}
	case <-time.After(time.Second):
		t.Error("did not receive initial update")
	}
}

func TestConnectionQueue_MaxConnections(t *testing.T) {
	cq := newConnectionQueue(2, nil)
	owner := &stubTransport{tb: t}

	conn1, res1 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res1.Code != StatusCodeOk || conn1 == nil {
		t.Fatal("first connection should succeed")
	}

	conn2, res2 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res2.Code != StatusCodeOk || conn2 == nil {
		t.Fatal("second connection should succeed")
	}

	conn3, res3 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res3.Code != StatusCodeResourceExhausted || conn3 != nil {
		t.Error("third connection should be rejected (max 2)")
	}

	if cq.connectionCount() != 2 {
		t.Errorf("expected 2 connections, got %d", cq.connectionCount())
	}

	cq.deregisterConnection(conn1.ID)
	conn4, res4 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res4.Code != StatusCodeOk || conn4 == nil {
		t.Error("should be able to connect after one disconnects")
	}
}

// registerOwnedConnection checks the token expiry before it creates the connection so
// an already-expired token never gets a stream.
func TestConnectionQueue_RegisterOwnedConnection_TokenExpiry(t *testing.T) {
	t.Run("accepts a token that has not expired", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		owner := &stubTransport{tb: t}

		valid := HandlerContext{tokenExpiry: time.Now().Add(time.Hour)}
		conn, res := cq.registerOwnedConnection(owner, valid, nil)
		if res.Code != StatusCodeOk || conn == nil {
			t.Fatalf("unexpired token should register, got conn=%v res=%v", conn, res)
		}
		if got := cq.getConnectionExpiry(conn); !got.Equal(valid.tokenExpiry) {
			t.Errorf("expiry = %v, want %v", got, valid.tokenExpiry)
		}
	})

	t.Run("rejects a token that has already expired", func(t *testing.T) {
		cq := newConnectionQueue(0, nil)
		owner := &stubTransport{tb: t}

		// The token expired one second before registration.
		expired := HandlerContext{tokenExpiry: time.Now().Add(-time.Second)}
		conn, res := cq.registerOwnedConnection(owner, expired, nil)
		if res.Code != StatusCodeUnauthenticated || conn != nil {
			t.Fatalf("expired token should be rejected, got conn=%v res=%v", conn, res)
		}
		if res.Error != "Token expired" {
			t.Errorf("error = %q, want %q", res.Error, "Token expired")
		}
		if cq.connectionCount() != 0 {
			t.Errorf("expected 0 connections after rejected expiry, got %d", cq.connectionCount())
		}
	})
}

func TestConnectionQueue_SetMaxConnections(t *testing.T) {
	cq := newConnectionQueue(1, nil)
	owner := &stubTransport{tb: t}

	cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	conn2, res2 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res2.Code != StatusCodeResourceExhausted || conn2 != nil {
		t.Error("second connection should be rejected")
	}

	cq.setMaxConnections(2)
	conn3, res3 := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res3.Code != StatusCodeOk || conn3 == nil {
		t.Error("should succeed after increasing limit")
	}
}

// TestConnectionQueue_NotifyUpdate verifies which registered connections receive a pushed update
// every eligible connection gets it, value updates are filtered by read scope, and connections that are already
// closing are skipped even while they are still in the queue
func TestConnectionQueue_NotifyUpdate(t *testing.T) {
	t.Run("delivers to every connection", func(t *testing.T) {
		cq := newConnectionQueue(0, nil)

		owner := &stubTransport{tb: t}
		handlerContext := HandlerContext{
			readScopes:   map[string]struct{}{st2138.ScopeOp: {}},
			authzEnabled: true,
		}

		conn1, _ := cq.registerOwnedConnection(owner, handlerContext, nil)
		conn2, _ := cq.registerOwnedConnection(owner, handlerContext, nil)

		update := &protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{
				Value: &protos.PushUpdates_PushValue{
					Oid: "test/param",
				},
			},
		}

		cq.notifyUpdate(update, st2138.ScopeOp)

		checkUpdate := func(name string, conn *Connection) {
			select {
			case received := <-conn.Updates:
				pv, ok := received.Kind.(*protos.PushUpdates_Value)
				if !ok || pv.Value.GetOid() != "test/param" {
					t.Errorf("%s: expected OID 'test/param'", name)
				}
			case <-time.After(time.Second):
				t.Errorf("%s: did not receive update", name)
			}
		}

		checkUpdate("conn1", conn1)
		checkUpdate("conn2", conn2)
	})

	// The update is published with the mon scope. Connections that can read mon receive it, and the cfg-only connection does not.
	t.Run("filters value updates by scope", func(t *testing.T) {
		cq := newConnectionQueue(0, nil)
		owner := &stubTransport{tb: t}

		matchingConn, _ := cq.registerOwnedConnection(owner, HandlerContext{
			readScopes:   map[string]struct{}{st2138.ScopeMon: {}},
			authzEnabled: true,
		}, nil)
		matchingWriteConn, _ := cq.registerOwnedConnection(owner, HandlerContext{
			readScopes:   map[string]struct{}{st2138.ScopeMon: {}},
			writeScopes:  map[string]struct{}{st2138.ScopeMon: {}},
			authzEnabled: true,
		}, nil)
		nonMatchingConn, _ := cq.registerOwnedConnection(owner, HandlerContext{
			readScopes:   map[string]struct{}{st2138.ScopeCfg: {}},
			authzEnabled: true,
		}, nil)

		update := &protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{
				Value: &protos.PushUpdates_PushValue{Oid: "test/param"},
			},
		}

		cq.notifyUpdate(update, st2138.ScopeMon)

		select {
		case <-matchingConn.Updates:
		case <-time.After(time.Second):
			t.Fatal("matching connection did not receive value update")
		}

		select {
		case <-matchingWriteConn.Updates:
		case <-time.After(time.Second):
			t.Fatal("matching write-scope connection did not receive value update")
		}

		select {
		case <-nonMatchingConn.Updates:
			t.Fatal("non-matching connection should not receive value update")
		default:
		}
	})

	t.Run("skips a connection that expired but has not been swept", func(t *testing.T) {
		clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))

		// The background sweeper never runs, so nothing closes Done on its own.
		cq := newConnectionQueueWithOptions(0, nil, withClock(clock.Now), withExpirySweepInterval(0)).(*connectionQueue)
		owner := &stubTransport{tb: t}

		// A soon-to-expire connection
		shortLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}

		// Its token expires in an hour, so it stays valid for the whole test.
		longLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		t.Cleanup(func() {
			cq.deregisterConnection(shortLived.ID)
			cq.deregisterConnection(longLived.ID)
			cq.shutdown(context.Background())
		})

		// Expires the short-lived connection, while the long-lived connection is still alive
		clock.Advance(2 * time.Minute)

		cq.notifyUpdate(&protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{Value: &protos.PushUpdates_PushValue{Oid: "p"}},
		}, "")

		if len(shortLived.Updates) != 0 {
			t.Error("expired connection must not receive the update")
		}
		if len(longLived.Updates) != 1 {
			t.Error("unexpired connection must still receive the update")
		}
	})

	t.Run("skips a closing connection that is still registered", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withExpirySweepInterval(0)).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		owner := &stubTransport{tb: t}

		// Neither connection has an expiry, so only the closing state can exclude one of them.
		closingConn, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register closing connection: %v", res)
		}
		openConn, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register open connection: %v", res)
		}

		// shutdownConnection closes Done, then blocks until the connection deregisters.
		// Nothing deregisters it yet, so the connection stays in the queue in its closing state.
		shutdownDone := make(chan struct{})
		go func() {
			defer close(shutdownDone)
			cq.shutdownConnection(context.Background(), closingConn)
		}()
		<-closingConn.Done

		cq.notifyUpdate(&protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{Value: &protos.PushUpdates_PushValue{Oid: "p"}},
		}, "")

		if len(closingConn.Updates) != 0 {
			t.Error("closing connection received an update")
		}
		if len(openConn.Updates) != 1 {
			t.Errorf("open connection has %d updates, want 1", len(openConn.Updates))
		}

		cq.deregisterConnection(closingConn.ID)
		<-shutdownDone
		cq.deregisterConnection(openConn.ID)
	})
}

func TestIsValueUpdate_NilUpdate(t *testing.T) {
	if isValueUpdate(nil) {
		t.Error("expected nil update not to be treated as value update")
	}
}

func TestConnectionQueue_Shutdown(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	conn1, _ := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	conn2, _ := cq.registerOwnedConnection(owner, HandlerContext{}, nil)

	go func() {
		<-conn1.Done
		cq.deregisterConnection(conn1.ID)
	}()

	go func() {
		<-conn2.Done
		cq.deregisterConnection(conn2.ID)
	}()

	cq.shutdown(context.Background())

	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections after shutdown, got %d", cq.connectionCount())
	}
}

func TestConnectionQueue_Shutdown_RejectsNewConnections(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	conn, _ := cq.registerOwnedConnection(owner, HandlerContext{}, nil)

	go func() {
		<-conn.Done
		cq.deregisterConnection(conn.ID)
	}()

	cq.shutdown(context.Background())

	conn, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
	if res.Code != StatusCodeInternal || conn != nil {
		t.Error("should reject new connections after shutdown")
	}
}

// TestConnectionQueue_Shutdown_StopsExpirySweeper covers the lifecycle of the
// background expiry sweeper goroutine: it starts lazily only when a connection has an expiry,
// and shutdown stops it and waits for it to exit.
func TestConnectionQueue_Shutdown_StopsExpirySweeper(t *testing.T) {
	// shutdown waits for the sweeper to exit, so a sweeper that never stops would
	// hang it. The timeout is a separate wrapper around the call, to detect a hang, so a leaked
	// sweeper fails the test instead of blocking it forever.
	shutdownWithin := func(t *testing.T, cq *connectionQueue) {
		t.Helper()
		done := make(chan struct{})

		go func() {
			cq.shutdown(context.Background())
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("shutdown did not return, the sweeper may not have stopped")
		}
	}

	// deregisterOnDone plays the transport: it removes the connection once Done closes.
	deregisterOnDone := func(cq *connectionQueue, conn *Connection) {
		go func() {
			<-conn.Done
			cq.deregisterConnection(conn.ID)
		}()
	}

	sweeperStarted := func(cq *connectionQueue) bool {
		cq.mu.Lock()
		defer cq.mu.Unlock()
		return cq.expirySweeperStarted
	}

	// These tests use non-zero sweep intervals to check that the background sweeper goroutine starts and stops.
	// The token expiries are an hour away so nothing actually expires.
	t.Run("sweeper exits when the queue shuts down", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withExpirySweepInterval(5*time.Millisecond)).(*connectionQueue)

		// The sweeper starts once a connection has an expiry.
		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: time.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		deregisterOnDone(cq, conn)

		// expirySweeperDone is closed when the sweeper goroutine returns.
		select {
		case <-cq.expirySweeperDone:
			t.Fatal("sweeper should be running before shutdown")
		default:
		}

		shutdownWithin(t, cq)

		select {
		case <-cq.expirySweeperDone:
		default:
			t.Fatal("sweeper is still running after shutdown")
		}
	})

	t.Run("sweeper starts only once a connection has an expiry", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withExpirySweepInterval(5*time.Millisecond)).(*connectionQueue)

		if sweeperStarted(cq) {
			t.Fatal("sweeper should not start before any connection registers")
		}

		noExpiry, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		deregisterOnDone(cq, noExpiry)
		if sweeperStarted(cq) {
			t.Fatal("sweeper should not start for a connection without an expiry")
		}

		withExpiry, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: time.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		deregisterOnDone(cq, withExpiry)
		if !sweeperStarted(cq) {
			t.Fatal("sweeper should start once a connection has an expiry")
		}

		shutdownWithin(t, cq)
		select {
		case <-cq.expirySweeperDone:
		default:
			t.Fatal("sweeper is still running after shutdown")
		}
	})

	t.Run("setting an expiry on an existing connection starts the sweeper", func(t *testing.T) {
		cq := newConnectionQueueWithOptions(0, nil, withExpirySweepInterval(5*time.Millisecond)).(*connectionQueue)

		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		deregisterOnDone(cq, conn)
		if sweeperStarted(cq) {
			t.Fatal("sweeper should not start for a connection without an expiry")
		}

		if !cq.setConnectionExpiry(conn, time.Now().Add(time.Hour)) {
			t.Fatal("expected setConnectionExpiry to succeed")
		}
		if !sweeperStarted(cq) {
			t.Fatal("sweeper should start when an expiry is set on an existing connection")
		}

		shutdownWithin(t, cq)
	})
}

func TestConnectionQueue_ShutdownOwner(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	ownerA := &stubTransport{tb: t}
	ownerB := &stubTransport{tb: t}

	connA, _ := cq.registerOwnedConnection(ownerA, HandlerContext{}, nil)
	connB, _ := cq.registerOwnedConnection(ownerB, HandlerContext{}, nil)

	go func() {
		<-connA.Done
		cq.deregisterConnection(connA.ID)
	}()

	select {
	case <-connB.Done:
		t.Fatal("unexpected shutdown signal for unrelated owner")
	default:
	}

	cq.shutdownOwner(context.Background(), ownerA)

	if cq.connectionCount() != 1 {
		t.Fatalf("expected one remaining connection after owner shutdown, got %d", cq.connectionCount())
	}

	select {
	case <-connB.Done:
		t.Fatal("unexpected shutdown signal for unrelated owner")
	default:
	}

	cq.deregisterConnection(connB.ID)
}

func TestConnectionQueue_ShutdownConnection_AlreadyClosed(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	conn, _ := cq.registerOwnedConnection(owner, HandlerContext{}, nil)

	go func() {
		<-conn.Done
		cq.deregisterConnection(conn.ID)
	}()

	close(conn.Done) // simulate connection already closed

	cq.shutdownConnection(context.Background(), conn)

	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections after shutdown, got %d", cq.connectionCount())
	}
}

func TestConectionQueue_ShutdownConnection_Deadline(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	owner := &stubTransport{tb: t}

	conn, _ := cq.registerOwnedConnection(owner, HandlerContext{}, nil)

	// don't deregister

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	cq.shutdownConnection(ctx, conn)

	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections after shutdown, got %d", cq.connectionCount())
	}
}

func TestConnectionQueue_ShutdownConnection_OneDeadline(t *testing.T) {
	cq := newConnectionQueue(0, nil)
	ownerA := &stubTransport{tb: t}
	ownerB := &stubTransport{tb: t}

	connA, _ := cq.registerOwnedConnection(ownerA, HandlerContext{}, nil)
	connB, _ := cq.registerOwnedConnection(ownerB, HandlerContext{}, nil)

	// only properly deregsiter connA, leave connB hanging

	go func() {
		<-connA.Done
		cq.deregisterConnection(connA.ID)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	cq.shutdownConnection(ctx, connA)
	cq.shutdownConnection(ctx, connB)

	if cq.connectionCount() != 0 {
		t.Errorf("expected 0 connections after shutdown, got %d", cq.connectionCount())
	}
}

func TestConnectionQueue_InjectedLogger(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cq := newConnectionQueue(10, log)
	conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
	if res.Code != StatusCodeOk {
		t.Fatalf("registerOwnedConnection: %v", res)
	}
	cq.deregisterConnection(conn.ID)

	out := buf.String()
	if !strings.Contains(out, `"msg":"Streaming connection registered"`) {
		t.Fatalf("expected registration log, got %s", out)
	}
	if !strings.Contains(out, `"component":"connection-queue"`) {
		t.Fatalf("expected component=connection-queue, got %s", out)
	}
}

func TestConnectionQueue_LoggerSilent(t *testing.T) {
	var buf bytes.Buffer
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })
	cq := newConnectionQueue(10, nil)
	conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
	if res.Code != StatusCodeOk {
		t.Fatalf("registerOwnedConnection: %v", res)
	}
	cq.deregisterConnection(conn.ID)

	out := buf.String()
	if strings.Contains(out, `"msg":"Streaming connection registered"`) {
		t.Fatalf("expected no registration log, got %s", out)
	}
	if strings.Contains(out, `"component":"connection-queue"`) {
		t.Fatalf("expected no component=connection-queue, got %s", out)
	}
}

// TestConnectionCloseReason_String verifies the log-friendly name of each close
// reason, including the fallback for a value outside the defined set.
func TestConnectionCloseReason_String(t *testing.T) {
	tests := []struct {
		name   string
		reason ConnectionCloseReason
		want   string
	}{
		{"none", CloseReasonNone, "none"},
		{"shutdown", CloseReasonShutdown, "shutdown"},
		{"expired", CloseReasonExpired, "expired"},
		{"unknown", ConnectionCloseReason(99), "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.reason.String(); got != tt.want {
				t.Errorf("ConnectionCloseReason(%d).String() = %q, want %q", tt.reason, got, tt.want)
			}
		})
	}
}

// TestConnection_RecordCloseReason verifies that the first close reason wins.
// Recording a reason is what marks a connection as closing, so a second
// attempt (for example, an expiry after shutdown already claimed it) is
// refused and the original reason is kept.
func TestConnection_RecordCloseReason(t *testing.T) {
	t.Run("records reason when not closing", func(t *testing.T) {
		conn := &Connection{}
		if !conn.recordCloseReason(CloseReasonShutdown) {
			t.Fatal("expected recordCloseReason to succeed")
		}
		if conn.CloseReason() != CloseReasonShutdown {
			t.Errorf("close reason = %s, want shutdown", conn.CloseReason())
		}
	})

	t.Run("rejects when already closing", func(t *testing.T) {
		conn := &Connection{closeReason: CloseReasonShutdown}
		if conn.recordCloseReason(CloseReasonExpired) {
			t.Fatal("expected markClosing to fail when a reason is already set")
		}
		if conn.CloseReason() != CloseReasonShutdown {
			t.Errorf("close reason = %s, want shutdown", conn.CloseReason())
		}
	})
}

// TestConnectionQueue_SetConnectionExpiryWithMutexHeld verifies the locked
// variant used on the registration path. The test takes cq.mu itself around
// each call, as callers do. An expiry is only stored for a connection that is
// registered and not already closing.
func TestConnectionQueue_SetConnectionExpiryWithMutexHeld(t *testing.T) {
	t.Run("sets expiry on registered connection", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}

		expiry := time.Now().Add(time.Hour).UTC()
		cq.mu.Lock()
		ok := cq.setConnectionExpiryWithMutexHeld(conn, expiry)
		cq.mu.Unlock()
		if !ok {
			t.Fatal("expected setConnectionExpiryWithMutexHeld to succeed")
		}
		if got := cq.getConnectionExpiry(conn); !got.Equal(expiry) {
			t.Errorf("expiry = %v, want %v", got, expiry)
		}
	})

	t.Run("rejects unregistered connection", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		conn := &Connection{ID: 1}
		expiry := time.Now().Add(time.Hour)

		cq.mu.Lock()
		ok := cq.setConnectionExpiryWithMutexHeld(conn, expiry)
		cq.mu.Unlock()
		if ok {
			t.Fatal("expected setConnectionExpiryWithMutexHeld to fail for an unregistered connection")
		}
		if got := cq.getConnectionExpiry(conn); !got.IsZero() {
			t.Errorf("expiry = %v, want zero", got)
		}
	})

	t.Run("rejects connection that is already closing", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}
		// Recording a close reason is what marks the connection as closing. A
		// token refresh arriving after that must not revive it.
		if !conn.recordCloseReason(CloseReasonShutdown) {
			t.Fatal("expected recordCloseReason to succeed")
		}

		expiry := time.Now().Add(time.Hour)
		cq.mu.Lock()
		ok := cq.setConnectionExpiryWithMutexHeld(conn, expiry)
		cq.mu.Unlock()
		if ok {
			t.Fatal("expected setConnectionExpiryWithMutexHeld to fail for a closing connection")
		}
		if got := cq.getConnectionExpiry(conn); !got.IsZero() {
			t.Errorf("expiry = %v, want zero", got)
		}
	})
}

// TestConnectionQueue_SetConnectionExpiry verifies the wrapper that takes
// cq.mu itself, for callers that do not already hold the queue lock.
func TestConnectionQueue_SetConnectionExpiry(t *testing.T) {
	t.Run("sets expiry on registered connection", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}

		expiry := time.Now().Add(time.Hour).UTC()
		if !cq.setConnectionExpiry(conn, expiry) {
			t.Fatal("expected setConnectionExpiry to succeed")
		}
		if got := cq.getConnectionExpiry(conn); !got.Equal(expiry) {
			t.Errorf("expiry = %v, want %v", got, expiry)
		}
	})

	t.Run("rejects unregistered connection", func(t *testing.T) {
		cq := newConnectionQueue(0, nil).(*connectionQueue)
		conn := &Connection{ID: 1}
		expiry := time.Now().Add(time.Hour)

		if cq.setConnectionExpiry(conn, expiry) {
			t.Fatal("expected setConnectionExpiry to fail for an unregistered connection")
		}
		if got := cq.getConnectionExpiry(conn); !got.IsZero() {
			t.Errorf("expiry = %v, want zero", got)
		}
	})
}

// refreshConnections moves every live connection of one identity to a new
// expiry and replaces its token and scopes. It returns how many it refreshed.
func TestConnectionQueue_RefreshConnections(t *testing.T) {
	start := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	identityA := connectionIdentity{sid: "session-a"}
	identityB := connectionIdentity{sid: "session-b"}
	oldToken := &jwt.Token{Raw: "old-token"}
	newToken := &jwt.Token{Raw: "new-token"}

	// newQueue returns a queue driven by a manual clock with the sweeper disabled
	// so the tests control exactly when expiry is evaluated.
	newQueue := func(t *testing.T) (*connectionQueue, *manualClock) {
		t.Helper()

		clock := newManualClock(start)

		cq := newConnectionQueueWithOptions(0, nil, withClock(clock.Now), withExpirySweepInterval(0), withExpiryGracePeriod(time.Second)).(*connectionQueue)
		stopQueueOnCleanup(t, cq)

		return cq, clock
	}

	register := func(t *testing.T, cq *connectionQueue, identity connectionIdentity, expiry time.Time) *Connection {
		t.Helper()

		hc := HandlerContext{
			Token:       oldToken,
			readScopes:  map[string]struct{}{"old:r": {}},
			writeScopes: map[string]struct{}{"old:w": {}},
			identity:    identity,
			tokenExpiry: expiry,
		}

		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, hc, nil)
		if res.Code != StatusCodeOk || conn == nil {
			t.Fatalf("registerOwnedConnection: conn=%v res=%v", conn, res)
		}

		return conn
	}

	// getTokenAndScopes returns the connection's token and its read and write scope names, sorted
	getTokenAndScopes := func(cq *connectionQueue, conn *Connection) (token *jwt.Token, read, write []string) {
		cq.mu.Lock()
		defer cq.mu.Unlock()

		for scope := range conn.HandlerContext.readScopes {
			read = append(read, scope)
		}
		for scope := range conn.HandlerContext.writeScopes {
			write = append(write, scope)
		}
		slices.Sort(read)
		slices.Sort(write)

		return conn.HandlerContext.Token, read, write
	}

	// assertUnchanged fails if the connection no longer has its original expiry, token and scopes.
	assertUnchanged := func(t *testing.T, cq *connectionQueue, conn *Connection, wantExpiry time.Time) {
		t.Helper()

		expiry := cq.getConnectionExpiry(conn)
		token, read, write := getTokenAndScopes(cq, conn)

		if !expiry.Equal(wantExpiry) {
			t.Errorf("expiry = %v, want unchanged %v", expiry, wantExpiry)
		}
		if token != oldToken {
			t.Error("token should be unchanged")
		}
		if !slices.Equal(read, []string{"old:r"}) || !slices.Equal(write, []string{"old:w"}) {
			t.Errorf("scopes should be unchanged, got read=%v write=%v", read, write)
		}
	}

	refreshed := HandlerContext{
		Token:       newToken,
		readScopes:  map[string]struct{}{"new:r": {}},
		writeScopes: map[string]struct{}{"new:w": {}},
	}

	t.Run("refreshes matching connections", func(t *testing.T) {
		cq, clock := newQueue(t)
		// Two connections share identityA. The third belongs to identityB and
		// must come through the refresh untouched.
		first := register(t, cq, identityA, clock.Now().Add(time.Minute))
		second := register(t, cq, identityA, clock.Now().Add(2*time.Minute))
		otherExpiry := clock.Now().Add(3 * time.Minute)
		other := register(t, cq, identityB, otherExpiry)

		newExpiry := clock.Now().Add(time.Hour)
		if got := cq.refreshConnections(identityA, newExpiry, refreshed); got != 2 {
			t.Fatalf("refreshConnections = %d, want 2", got)
		}
		for i, conn := range []*Connection{first, second} {
			if expiry := cq.getConnectionExpiry(conn); !expiry.Equal(newExpiry) {
				t.Errorf("connection %d expiry = %v, want %v", i, expiry, newExpiry)
			}

			token, read, write := getTokenAndScopes(cq, conn)
			if token != newToken {
				t.Errorf("connection %d token was not replaced", i)
			}
			if !slices.Equal(read, []string{"new:r"}) {
				t.Errorf("connection %d read scopes = %v, want only the new token's [new:r]", i, read)
			}
			if !slices.Equal(write, []string{"new:w"}) {
				t.Errorf("connection %d write scopes = %v, want only the new token's [new:w]", i, write)
			}
		}
		assertUnchanged(t, cq, other, otherExpiry)
	})

	// The next five subtests are the refreshes that must be refused. Each expects
	// zero matches and the connection left exactly as it registered.
	t.Run("returns zero for an empty identity", func(t *testing.T) {
		cq, clock := newQueue(t)

		originalExpiry := clock.Now().Add(time.Minute)
		conn := register(t, cq, connectionIdentity{}, originalExpiry)

		if got := cq.refreshConnections(connectionIdentity{}, clock.Now().Add(time.Hour), refreshed); got != 0 {
			t.Fatalf("refreshConnections = %d, want 0", got)
		}
		assertUnchanged(t, cq, conn, originalExpiry)
	})

	t.Run("returns zero while the queue is shutting down", func(t *testing.T) {
		cq, clock := newQueue(t)
		originalExpiry := clock.Now().Add(time.Minute)
		conn := register(t, cq, identityA, originalExpiry)

		cq.mu.Lock()
		cq.shuttingDown = true
		cq.mu.Unlock()

		if got := cq.refreshConnections(identityA, clock.Now().Add(time.Hour), refreshed); got != 0 {
			t.Fatalf("refreshConnections = %d, want 0", got)
		}
		assertUnchanged(t, cq, conn, originalExpiry)
	})

	t.Run("returns zero when no connection matches the identity", func(t *testing.T) {
		cq, clock := newQueue(t)
		originalExpiry := clock.Now().Add(time.Minute)
		conn := register(t, cq, identityA, originalExpiry)

		if got := cq.refreshConnections(identityB, clock.Now().Add(time.Hour), refreshed); got != 0 {
			t.Fatalf("refreshConnections = %d, want 0", got)
		}
		assertUnchanged(t, cq, conn, originalExpiry)
	})

	t.Run("returns zero for a connection that has already expired", func(t *testing.T) {
		cq, clock := newQueue(t)
		originalExpiry := clock.Now().Add(time.Minute)
		conn := register(t, cq, identityA, originalExpiry)

		clock.Advance(2 * time.Minute)
		if got := cq.refreshConnections(identityA, clock.Now().Add(time.Hour), refreshed); got != 0 {
			t.Fatalf("refreshConnections = %d, want 0", got)
		}
		assertUnchanged(t, cq, conn, originalExpiry)
	})

	t.Run("returns zero for a connection that is already closing", func(t *testing.T) {
		cq, clock := newQueue(t)
		originalExpiry := clock.Now().Add(time.Minute)
		conn := register(t, cq, identityA, originalExpiry)

		cq.mu.Lock()
		conn.recordCloseReason(CloseReasonShutdown)
		cq.mu.Unlock()

		if got := cq.refreshConnections(identityA, clock.Now().Add(time.Hour), refreshed); got != 0 {
			t.Fatalf("refreshConnections = %d, want 0", got)
		}
		assertUnchanged(t, cq, conn, originalExpiry)
	})

	t.Run("shortens a connection when the new expiry is earlier", func(t *testing.T) {
		cq, clock := newQueue(t)
		conn := register(t, cq, identityA, clock.Now().Add(time.Hour))

		shorter := clock.Now().Add(time.Minute)
		if got := cq.refreshConnections(identityA, shorter, refreshed); got != 1 {
			t.Fatalf("refreshConnections = %d, want 1", got)
		}
		if got := cq.getConnectionExpiry(conn); !got.Equal(shorter) {
			t.Fatalf("expiry = %v, want the earlier %v", got, shorter)
		}

		go func() {
			<-conn.Done
			cq.deregisterConnection(conn.ID)
		}()

		// Moves past the shortened expiry, and still before the original one.
		clock.Advance(2 * time.Minute)
		if got := cq.sweepExpiredConnections(); got != 1 {
			t.Fatalf("sweep after the shortened expiry = %d, want 1", got)
		}

		select {
		case <-conn.Done:
		case <-time.After(2 * time.Second):
			t.Fatal("connection was not closed at its shortened expiry")
		}
		if conn.CloseReason() != CloseReasonExpired {
			t.Errorf("close reason = %s, want expired", conn.CloseReason())
		}
	})

	// The tests below are meant to be run with -race:
	// go test -race -count=1 -v -run 'TestConnectionQueue_RefreshConnections/Test_Race_Conditions' ./pkg/catena/
	t.Run("Test Race Conditions", func(t *testing.T) {
		// A refresh arrives at the moment the sweep finds the connection expired. A broadcast runs at the same time
		// and reads the connection's scopes while the refresh may be replacing them.
		t.Run("refresh racing with the sweep", func(t *testing.T) {
			update := &protos.PushUpdates{
				Kind: &protos.PushUpdates_Value{Value: &protos.PushUpdates_PushValue{Oid: "test/param"}},
			}

			for i := 0; i < 200; i++ {
				cq, clock := newQueue(t)
				originalExpiry := clock.Now().Add(time.Minute)
				conn := register(t, cq, identityA, originalExpiry)
				newExpiry := clock.Now().Add(time.Hour)

				var matched, swept int
				runConcurrently(t,
					func() { matched = cq.refreshConnections(identityA, newExpiry, refreshed) },
					func() {
						clock.Advance(2 * time.Minute)
						swept = cq.sweepExpiredConnections()
					},
					func() { cq.notifyUpdate(update, "old:r") },
				)

				// Exactly one of them wins, the connection is either extended or expired.
				if matched+swept != 1 {
					t.Fatalf("iteration %d: matched=%d swept=%d, want exactly one of them to be 1", i, matched, swept)
				}

				reason, expiry := readState(cq, conn)
				token, _, _ := getTokenAndScopes(cq, conn)

				if matched == 1 {
					// If the refresh won the connection must be extended and not closed
					// and the new token and scopes must be set

					if reason != CloseReasonNone || !expiry.Equal(newExpiry) || token != newToken {
						t.Fatalf("iteration %d: refresh accepted but reason=%s expiry=%v newToken=%v", i, reason, expiry, token == newToken)
					}

					select {
					case <-conn.Done:
						t.Fatalf("iteration %d: connection with an accepted refresh was closed", i)
					default:
					}

					cq.deregisterConnection(conn.ID)
				} else {

					// If the sweep won the connection must be expired
					if reason != CloseReasonExpired || !expiry.Equal(originalExpiry) || token != oldToken {
						t.Fatalf("iteration %d: refresh rejected but reason=%s expiry=%v oldToken=%v", i, reason, expiry, token == oldToken)
					}

					go func() {
						<-conn.Done
						cq.deregisterConnection(conn.ID)
					}()
				}

				waitForCleanup(t, cq)

				if cq.connectionCount() != 0 {
					t.Fatalf("iteration %d: connection count = %d, want 0", i, cq.connectionCount())
				}
			}
		})

		// A refresh arrives while the queue is shutting down.
		t.Run("refresh racing with shutdown", func(t *testing.T) {
			for i := 0; i < 200; i++ {
				cq, clock := newQueue(t)
				originalExpiry := clock.Now().Add(time.Minute)
				conn := register(t, cq, identityA, originalExpiry)
				newExpiry := clock.Now().Add(time.Hour)

				go func() {
					<-conn.Done
					cq.deregisterConnection(conn.ID)
				}()

				var matched int
				runConcurrently(t,
					func() { matched = cq.refreshConnections(identityA, newExpiry, refreshed) },
					func() { cq.shutdown(context.Background()) },
				)

				// The refresh either landed before shutdown began or matched nothing.
				if matched != 0 && matched != 1 {
					t.Fatalf("iteration %d: refreshConnections = %d, want 0 or 1", i, matched)
				}

				reason, expiry := readState(cq, conn)
				token, _, _ := getTokenAndScopes(cq, conn)
				if matched == 1 {
					// If the refresh ran first the new expiry and token must be set
					if !expiry.Equal(newExpiry) || token != newToken {
						t.Fatalf("iteration %d: refresh accepted but expiry=%v newToken=%v", i, expiry, token == newToken)
					}
				} else {
					// If shutdown ran first the refresh must leave the original expiry and token
					if !expiry.Equal(originalExpiry) || token != oldToken {
						t.Fatalf("iteration %d: refresh rejected but expiry=%v oldToken=%v", i, expiry, token == oldToken)
					}
				}

				// Shutdown closes the connection either way.
				if reason != CloseReasonShutdown {
					t.Fatalf("iteration %d: close reason = %s, want shutdown", i, reason)
				}
				select {
				case <-conn.Done:
				default:
					t.Fatalf("iteration %d: Done was not closed", i)
				}
				if cq.connectionCount() != 0 {
					t.Fatalf("iteration %d: connection count = %d, want 0", i, cq.connectionCount())
				}
			}
		})
	})
}

// The sweeper marks expired connections as closing, then removes them asynchronously.
// These tests disable the background sweeper (interval 0) and call sweepExpiredConnections directly.
func TestConnectionQueue_SweepExpiredConnections(t *testing.T) {
	// waitForCount polls because removal happens on the sweep's cleanup
	// goroutines, not on the test goroutine.
	waitForCount := func(t *testing.T, cq connectionQueueInterface, want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cq.connectionCount() == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("connection count = %d, want %d", cq.connectionCount(), want)
	}

	stopConnectionQueue := func(cq connectionQueueInterface) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		cq.shutdown(ctx)
	}

	t.Run("removes only expired connections", func(t *testing.T) {
		clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
		cq := newConnectionQueueWithOptions(0, nil,
			withClock(clock.Now),
			withExpirySweepInterval(0),
			withExpiryGracePeriod(time.Second),
		).(*connectionQueue)
		t.Cleanup(func() { stopConnectionQueue(cq) })
		owner := &stubTransport{tb: t}

		// expires in a minute so is closed by the sweeper
		shortLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register short-lived connection: %v", res)
		}

		// expires in an hour so stays open for the whole test
		longLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register long-lived connection: %v", res)
		}

		// no expiry thus staying open for the whole test
		permanent, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register connection without expiry: %v", res)
		}

		// Nothing has expired yet.
		if got := cq.sweepExpiredConnections(); got != 0 {
			t.Fatalf("sweep before expiry = %d, want 0", got)
		}

		// Short-lived connection expires
		clock.Advance(2 * time.Minute)
		if got := cq.sweepExpiredConnections(); got != 1 {
			t.Fatalf("sweep = %d, want 1", got)
		}
		// shortLived is still registered because nothing has deregistered it yet
		// but it is already marked closing, so a second sweep must not count it again.
		if got := cq.sweepExpiredConnections(); got != 0 {
			t.Fatalf("sweep of an already closing connection = %d, want 0", got)
		}

		// deregister once Done closes.
		go func() {
			<-shortLived.Done
			cq.deregisterConnection(shortLived.ID)
		}()
		waitForCount(t, cq, 2)

		if shortLived.CloseReason() != CloseReasonExpired {
			t.Errorf("short-lived close reason = %s, want expired", shortLived.CloseReason())
		}
		select {
		case <-longLived.Done:
			t.Fatal("unexpired connection was swept")
		default:
		}
		select {
		case <-permanent.Done:
			t.Fatal("connection without expiry was swept")
		default:
		}
		cq.deregisterConnection(longLived.ID)
		cq.deregisterConnection(permanent.ID)
	})

	t.Run("force deregisters a connection that ignores Done", func(t *testing.T) {
		clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
		cq := newConnectionQueueWithOptions(0, nil,
			withClock(clock.Now),
			withExpirySweepInterval(0),
			withExpiryGracePeriod(20*time.Millisecond),
		).(*connectionQueue)
		t.Cleanup(func() { stopConnectionQueue(cq) })
		owner := &stubTransport{tb: t}

		// This test simulates a stuck transport. Nothing reads Done or deregisters shortLived
		// the only way it leaves the queue is through the watchdog in shutdownConnection force-removing it
		shortLivedConn, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register short-lived connection: %v", res)
		}

		// No expiry, so the sweep leaves it alone.
		longLivedConn, res := cq.registerOwnedConnection(owner, HandlerContext{}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register long-lived connection: %v", res)
		}

		clock.Advance(2 * time.Minute)
		if got := cq.sweepExpiredConnections(); got != 1 {
			t.Fatalf("sweep = %d, want 1", got)
		}
		// The count drops to 1 only once the grace period has run out and the watchdog has removed shortLived.
		waitForCount(t, cq, 1)

		if shortLivedConn.CloseReason() != CloseReasonExpired {
			t.Errorf("close reason = %s, want expired", shortLivedConn.CloseReason())
		}

		// After the force-removal, updates go only to the remaining connection.
		cq.notifyUpdate(&protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{Value: &protos.PushUpdates_PushValue{Oid: "p"}},
		}, "")

		if len(shortLivedConn.Updates) != 0 {
			t.Error("force-deregistered connection received an update")
		}

		select {
		case <-longLivedConn.Updates:
		default:
			t.Fatal("live connection did not receive the update")
		}

		cq.deregisterConnection(longLivedConn.ID)
	})

	// Once shutdown has claimed a connection, a sweep must not also try to close it.
	// The connection should keep CloseReasonShutdown even if its token has expired as well.
	t.Run("skips connections while the queue is shutting down", func(t *testing.T) {
		clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
		cq := newConnectionQueueWithOptions(0, nil,
			withClock(clock.Now),
			withExpirySweepInterval(0),
		).(*connectionQueue)
		t.Cleanup(func() { stopConnectionQueue(cq) })

		conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("registerOwnedConnection: %v", res)
		}

		// the connection is now expired
		clock.Advance(2 * time.Minute)

		// The fake transport waits for release before deregistering. That keeps the connection in the queue
		// and blocks shutdown while the test runs its sweep.
		release := make(chan struct{})
		go func() {
			<-conn.Done
			<-release
			cq.deregisterConnection(conn.ID)
		}()

		shutdownDone := make(chan struct{})
		go func() {
			cq.shutdown(context.Background())
			close(shutdownDone)
		}()

		// Done closing means shutdown has marked the queue as shutting down and
		// claimed the connection.
		select {
		case <-conn.Done:
		case <-time.After(time.Second):
			t.Fatal("shutdown did not signal the connection")
		}

		if got := cq.sweepExpiredConnections(); got != 0 {
			t.Fatalf("sweep during shutdown = %d, want 0", got)
		}
		if cq.connectionCount() != 1 {
			t.Fatalf("connection count = %d, want 1", cq.connectionCount())
		}
		if conn.CloseReason() != CloseReasonShutdown {
			t.Errorf("close reason = %s, want shutdown", conn.CloseReason())
		}

		close(release)
		select {
		case <-shutdownDone:
		case <-time.After(time.Second):
			t.Fatal("shutdown did not finish after the connection deregistered")
		}
		if cq.connectionCount() != 0 {
			t.Fatalf("connection count = %d, want 0", cq.connectionCount())
		}
	})

	// This test uses a real 10ms sweep interval. Nothing calls sweepExpiredConnections directly
	// the background sweeper has to find the expired connection on its own after the clock moves.
	t.Run("sweeps expired connections from the ticker loop", func(t *testing.T) {
		clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
		cq := newConnectionQueueWithOptions(0, nil,
			withClock(clock.Now),
			withExpirySweepInterval(10*time.Millisecond),
		).(*connectionQueue)
		t.Cleanup(func() { stopConnectionQueue(cq) })
		owner := &stubTransport{tb: t}

		// Expires in a minute, and is moved past that below.
		shortLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register short-lived connection: %v", res)
		}
		// Expires in an hour, so it stays valid for the whole test.
		longLived, res := cq.registerOwnedConnection(owner, HandlerContext{tokenExpiry: clock.Now().Add(time.Hour)}, nil)
		if res.Code != StatusCodeOk {
			t.Fatalf("register long-lived connection: %v", res)
		}

		go func() {
			<-shortLived.Done
			cq.deregisterConnection(shortLived.ID)
		}()

		// The next tick after this sees shortLived as expired.
		clock.Advance(2 * time.Minute)
		waitForCount(t, cq, 1)

		if shortLived.CloseReason() != CloseReasonExpired {
			t.Errorf("short-lived close reason = %s, want expired", shortLived.CloseReason())
		}

		select {
		case <-longLived.Done:
			t.Fatal("unexpired connection was swept")
		default:
		}

		cq.deregisterConnection(longLived.ID)
	})

	// setConnectionExpiry models a token refresh. The sweeper must use the expiry as it is during the sweep
	// rather than the one the connection originally registered with
	t.Run("sweep honours newly set connection expiry", func(t *testing.T) {
		t.Run("token expiry is shortened", func(t *testing.T) {
			clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
			cq := newConnectionQueueWithOptions(0, nil,
				withClock(clock.Now),
				withExpirySweepInterval(10*time.Millisecond),
			).(*connectionQueue)
			t.Cleanup(func() { stopConnectionQueue(cq) })

			// Registers with an hour, then is cut down to a minute.
			conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: clock.Now().Add(time.Hour)}, nil)
			if res.Code != StatusCodeOk {
				t.Fatalf("register connection: %v", res)
			}
			if !cq.setConnectionExpiry(conn, clock.Now().Add(time.Minute)) {
				t.Fatal("expected setConnectionExpiry to shorten the connection")
			}

			go func() {
				<-conn.Done
				cq.deregisterConnection(conn.ID)
			}()

			// Past the shortened expiry, and still before the original one.
			clock.Advance(2 * time.Minute)
			waitForCount(t, cq, 0)

			if conn.CloseReason() != CloseReasonExpired {
				t.Errorf("close reason = %s, want expired", conn.CloseReason())
			}

		})

		t.Run("token expiry is extended", func(t *testing.T) {
			clock := newManualClock(time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC))
			cq := newConnectionQueueWithOptions(0, nil,
				withClock(clock.Now),
				withExpirySweepInterval(10*time.Millisecond),
			).(*connectionQueue)
			t.Cleanup(func() { stopConnectionQueue(cq) })

			// Registers with a minute, then is extended to an hour.
			conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
			if res.Code != StatusCodeOk {
				t.Fatalf("register connection: %v", res)
			}

			if !cq.setConnectionExpiry(conn, clock.Now().Add(time.Hour)) {
				t.Fatal("expected setConnectionExpiry to extend the connection")
			}

			go func() {
				<-conn.Done
				cq.deregisterConnection(conn.ID)
			}()

			// Past the original minute, but  before the new hour expiry. The direct
			// sweep call below gives a deterministic check that nothing is expired
			clock.Advance(2 * time.Minute)

			if got := cq.sweepExpiredConnections(); got != 0 {
				t.Fatalf("sweep at the original expiry = %d, want 0", got)
			}

			select {
			case <-conn.Done:
				t.Fatal("connection with an extended expiry was swept at its original expiry")
			default:
			}

			// Move past the extended expiry
			clock.Advance(time.Hour)
			waitForCount(t, cq, 0)

			if conn.CloseReason() != CloseReasonExpired {
				t.Errorf("close reason = %s, want expired", conn.CloseReason())
			}
		})
	})

	// The tests below are meant to be run with -race:
	// go test -race -count=1 -v -run 'TestConnectionQueue_SweepExpiredConnections/Test_Race_Conditions' ./pkg/catena/
	//
	// Each test starts two operations at the same moment and repeats that many
	// times so the scheduler tries different orderings. Which operation wins is not deterministic,
	// so the checks accept either winner. What they check is that the end state is consistent despite whichever task won the race
	// The expected behaviour is that the connection is closed exactly once, removed from the queue, and released exactly once.
	t.Run("Test Race Conditions", func(t *testing.T) {
		raceStart := time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC)

		// The client disconnects (deregisters) at the same time a sweep
		// marks the connection to be expired.
		t.Run("deregister racing with the sweep", func(t *testing.T) {
			var sweepWins, deregisterWins int
			for i := 0; i < 200; i++ {
				clock := newManualClock(raceStart)
				cq := newConnectionQueueWithOptions(0, nil,
					withClock(clock.Now),
					withExpirySweepInterval(0),
				).(*connectionQueue)

				// ctxCancel runs when the queue releases the connection's
				// HandlerContext. Counting calls catches a double release.
				var releases atomic.Int32
				conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{
					tokenExpiry: clock.Now().Add(time.Minute),
					ctxCancel:   func() { releases.Add(1) },
				}, nil)
				if res.Code != StatusCodeOk {
					t.Fatalf("iteration %d: register: %v", i, res)
				}
				// Expire the connection so the sweep has something to close.
				clock.Advance(2 * time.Minute)

				swept := -1
				runConcurrently(t,
					func() { swept = cq.sweepExpiredConnections() },
					func() { cq.deregisterConnection(conn.ID) },
				)

				// The sweep counts 1 if it got there first, or 0 if the
				// deregister already removed the connection.
				if swept != 0 && swept != 1 {
					t.Fatalf("iteration %d: sweep = %d, want 0 or 1", i, swept)
				}
				if swept == 1 {
					sweepWins++
				} else {
					deregisterWins++
				}
				waitForCleanup(t, cq)

				if cq.connectionCount() != 0 {
					t.Fatalf("iteration %d: connection count = %d, want 0", i, cq.connectionCount())
				}
				if got := releases.Load(); got != 1 {
					t.Fatalf("iteration %d: connection released %d times, want 1", i, got)
				}
			}
			t.Logf("winners: sweep=%d deregister=%d", sweepWins, deregisterWins)
			t.Logf("sweep won %.1f%%", 100*float64(sweepWins)/float64(sweepWins+deregisterWins))
		})

		// A token refresh extends the expiry while the sweep is running
		t.Run("setConnectionExpiry racing with the sweep", func(t *testing.T) {
			var refreshWins, sweepWins int
			for i := 0; i < 200; i++ {
				clock := newManualClock(raceStart)
				cq := newConnectionQueueWithOptions(0, nil,
					withClock(clock.Now),
					withExpirySweepInterval(0),
				).(*connectionQueue)

				conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
				if res.Code != StatusCodeOk {
					t.Fatalf("iteration %d: register: %v", i, res)
				}
				// The connection is expired, and the refresh would move its
				// expiry an hour into the future.
				clock.Advance(2 * time.Minute)
				newExpiry := clock.Now().Add(time.Hour)

				var swept int
				var extended bool
				runConcurrently(t,
					func() { swept = cq.sweepExpiredConnections() },
					func() { extended = cq.setConnectionExpiry(conn, newExpiry) },
				)

				// Exactly one side must win. If the refresh landed first the
				// connection was not swept and keeps the new expiry. If the sweep
				// landed first it marked the connection closing, which makes
				// setConnectionExpiry refuse the refresh.
				reason, expiry := readState(cq, conn)
				if extended {
					refreshWins++
					if swept != 0 || reason != CloseReasonNone {
						t.Fatalf("iteration %d: refresh accepted but swept=%d reason=%s", i, swept, reason)
					}
					if !expiry.Equal(newExpiry) {
						t.Fatalf("iteration %d: expiry = %v, want %v", i, expiry, newExpiry)
					}

					select {
					case <-conn.Done:
						t.Fatalf("iteration %d: connection with an accepted refresh was closed", i)
					default:
					}

					cq.deregisterConnection(conn.ID)
				} else {
					sweepWins++
					if swept != 1 || reason != CloseReasonExpired {
						t.Fatalf("iteration %d: refresh rejected but swept=%d reason=%s", i, swept, reason)
					}

					go func() {
						<-conn.Done
						cq.deregisterConnection(conn.ID)
					}()
				}

				waitForCleanup(t, cq)

				if cq.connectionCount() != 0 {
					t.Fatalf("iteration %d: connection count = %d, want 0", i, cq.connectionCount())
				}
			}
			t.Logf("winners: refresh=%d sweep=%d", refreshWins, sweepWins)
			t.Logf("sweep won %.1f%%", 100*float64(sweepWins)/float64(refreshWins+sweepWins))
		})

		// The queue is shut down while the sweep loop is expiring the connection
		t.Run("shutdown racing with the sweep loop", func(t *testing.T) {
			var sweepWins, shutdownWins int
			for i := 0; i < 100; i++ {
				clock := newManualClock(raceStart)
				cq := newConnectionQueueWithOptions(0, nil,
					withClock(clock.Now),
					withExpirySweepInterval(time.Millisecond),
					withExpiryGracePeriod(time.Second),
				).(*connectionQueue)

				conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: clock.Now().Add(time.Minute)}, nil)
				if res.Code != StatusCodeOk {
					t.Fatalf("iteration %d: register: %v", i, res)
				}

				go func() {
					<-conn.Done
					cq.deregisterConnection(conn.ID)
				}()

				runConcurrently(t,
					// Advancing the clock expires the connection, which the
					// sweep loop running in the background then detects.
					func() { clock.Advance(2 * time.Minute) },
					func() {
						// Vary the delay so shutdown lands before, during and after a sweep tick.
						time.Sleep(time.Duration(i%10) * 200 * time.Microsecond)
						cq.shutdown(context.Background())
					},
				)

				reason, _ := readState(cq, conn)
				switch reason {
				case CloseReasonExpired:
					sweepWins++
				case CloseReasonShutdown:
					shutdownWins++
				default:
					t.Fatalf("iteration %d: close reason = %s, want expired or shutdown", i, reason)
				}

				select {
				case <-conn.Done:
				default:
					t.Fatalf("iteration %d: Done was not closed", i)
				}
				if cq.connectionCount() != 0 {
					t.Fatalf("iteration %d: connection count = %d, want 0", i, cq.connectionCount())
				}

			}
			t.Logf("winners: sweep=%d shutdown=%d", sweepWins, shutdownWins)
			t.Logf("sweep won %.1f%%", 100*float64(sweepWins)/float64(sweepWins+shutdownWins))
		})

		// Registering a connection with an expiry starts the sweeper. If that
		// lands just after shutdown has checked whether a sweeper is running,
		// the new sweeper would never be stopped. The queue prevents this by
		// refusing to start a sweeper once shuttingDown is set.
		t.Run("registration racing with shutdown does not leave a sweeper behind", func(t *testing.T) {
			var registrationWins, shutdownWins int
			for i := 0; i < 200; i++ {
				cq := newConnectionQueueWithOptions(0, nil,
					withExpirySweepInterval(time.Millisecond),
					withExpiryGracePeriod(time.Second),
				).(*connectionQueue)

				var registered *Connection
				runConcurrently(t,
					func() {
						// Create and register a connection that would start the sweeper
						time.Sleep(time.Duration(i%10) * 100 * time.Microsecond)
						conn, res := cq.registerOwnedConnection(&stubTransport{tb: t}, HandlerContext{tokenExpiry: time.Now().Add(time.Minute)}, nil)

						if res.Code == StatusCodeOk {
							registered = conn
							go func() {
								<-conn.Done
								cq.deregisterConnection(conn.ID)
							}()
						}
					},
					func() { cq.shutdown(context.Background()) },
				)

				// Registration may have been rejected (shutdown won) or accepted (registration won)
				// no sweeper can still be running once shutdown has returned.
				select {
				case <-cq.expirySweeperDone:
				default:
					t.Fatalf("iteration %d: sweeper done channel is not closed after shutdown", i)
				}

				// A connection that registered in time must have been closed by the shutdown.
				if registered != nil {
					registrationWins++
					select {
					case <-registered.Done:
					case <-time.After(2 * time.Second):
						t.Fatalf("iteration %d: registered connection was not closed by shutdown", i)
					}
				} else {
					shutdownWins++
				}
			}
			t.Logf("winners: registration=%d shutdown=%d", registrationWins, shutdownWins)
			t.Logf("registration won %.1f%%", 100*float64(registrationWins)/float64(registrationWins+shutdownWins))
		})

		// One transport shuts down its own connections while a sweep expires one of them. Owner A's expired
		// connection must be closed exactly once by whichever wins. Owner B's connection has no expiry and a different so its untouched
		t.Run("shutdownOwner racing with the sweep", func(t *testing.T) {
			var sweepWins, shutdownOwnerWins int
			for i := 0; i < 200; i++ {
				clock := newManualClock(raceStart)
				cq := newConnectionQueueWithOptions(0, nil,
					withClock(clock.Now),
					withExpirySweepInterval(0),
				).(*connectionQueue)

				ownerA := &stubTransport{tb: t}
				ownerB := &stubTransport{tb: t}

				var releases atomic.Int32
				connA, res := cq.registerOwnedConnection(ownerA, HandlerContext{
					tokenExpiry: clock.Now().Add(time.Minute),
					ctxCancel:   func() { releases.Add(1) },
				}, nil)
				if res.Code != StatusCodeOk {
					t.Fatalf("iteration %d: register owner A: %v", i, res)
				}
				connB, res := cq.registerOwnedConnection(ownerB, HandlerContext{}, nil)
				if res.Code != StatusCodeOk {
					t.Fatalf("iteration %d: register owner B: %v", i, res)
				}

				go func() {
					<-connA.Done
					cq.deregisterConnection(connA.ID)
				}()

				clock.Advance(2 * time.Minute)

				runConcurrently(t,
					func() { cq.sweepExpiredConnections() },
					func() { cq.shutdownOwner(context.Background(), ownerA) },
				)
				waitForCleanup(t, cq)

				reasonA, _ := readState(cq, connA)
				switch reasonA {
				case CloseReasonExpired:
					sweepWins++
				case CloseReasonShutdown:
					shutdownOwnerWins++
				default:
					t.Fatalf("iteration %d: close reason = %s, want expired or shutdown", i, reasonA)
				}
				select {
				case <-connA.Done:
				default:
					t.Fatalf("iteration %d: Done was not closed", i)
				}
				if got := releases.Load(); got != 1 {
					t.Fatalf("iteration %d: connection released %d times, want 1", i, got)
				}

				// The separately owned connection is left as is.
				if cq.connectionCount() != 1 {
					t.Fatalf("iteration %d: connection count = %d, want 1 (owner B)", i, cq.connectionCount())
				}
				if reasonB, _ := readState(cq, connB); reasonB != CloseReasonNone {
					t.Fatalf("iteration %d: owner B close reason = %s, want none", i, reasonB)
				}
				select {
				case <-connB.Done:
					t.Fatalf("iteration %d: owner B connection was closed", i)
				default:
				}

				cq.deregisterConnection(connB.ID)
			}
			t.Logf("winners: sweep=%d shutdownOwner=%d", sweepWins, shutdownOwnerWins)
			t.Logf("sweep won %.1f%%", 100*float64(sweepWins)/float64(sweepWins+shutdownOwnerWins))
		})
	})
}

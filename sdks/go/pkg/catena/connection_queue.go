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

/**
 * @brief Unified streaming connection queue for REST (SSE) and gRPC servers.
 * @file connection_queue.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Christian Twarog (christian.twarog@rossvideo.com)
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @author Keon Foster (keon.foster@rossvideo.com)
 * @date 2026-09-23
 */

package catena

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/rossvideo/catena/sdks/go/pkg/protos"
)

// ConnectionCloseReason is why the queue closed a connection. CloseReasonNone
// means the connection is still open.
type ConnectionCloseReason int32

const (
	// CloseReasonNone means the connection is still open.
	CloseReasonNone ConnectionCloseReason = iota
	// CloseReasonShutdown means the connection was shut down by the server.
	CloseReasonShutdown
	// CloseReasonExpired means the connection's token expiry has passed.
	CloseReasonExpired
)

const (
	defaultExpirySweepInterval = time.Second
	defaultExpiryGracePeriod   = 5 * time.Second
)

func (r ConnectionCloseReason) String() string {
	switch r {
	case CloseReasonNone:
		return "none"
	case CloseReasonShutdown:
		return "shutdown"
	case CloseReasonExpired:
		return "expired"
	default:
		return "unknown"
	}
}

// Connection is one active streaming connection (SSE or gRPC).
//
// Updates carries the PushUpdates that the transport writes to its stream.
// The queue closes Done when the connection must end, either because the
// server is shutting down or because its token expired. A transport must end
// its stream when Done closes. It may read CloseReason after that to choose
// the status it returns. An update counts as sent once the queue puts it on
// Updates, so the transport writes whatever it reads from Updates without
// re-checking the token. The queue stops queueing updates to a connection once
// its expiry passes or it starts closing.
type Connection struct {
	ID             int
	Updates        chan *protos.PushUpdates
	Done           chan struct{}
	HandlerContext HandlerContext
	owner          Transport
	expiry         time.Time
	closeReason    ConnectionCloseReason
	identity       connectionIdentity
}

// connectionQueue manages streaming connections for both REST (SSE) and gRPC servers.
// It provides thread-safe connection registration, broadcast updates, and graceful shutdown.
type connectionQueue struct {
	mu             sync.Mutex
	connections    map[int]*Connection
	nextConnID     int
	maxConnections int
	shuttingDown   bool
	cond           *sync.Cond
	log            *slog.Logger

	now                  func() time.Time
	expirySweepInterval  time.Duration
	expiryGracePeriod    time.Duration
	expiryCleanupWg      sync.WaitGroup
	expirySweeperStopped chan struct{}
	expirySweeperDone    chan struct{}
	expirySweeperStarted bool
	stopOnce             sync.Once
}

type connectionQueueInterface interface {
	setMaxConnections(max int)
	registerOwnedConnection(owner Transport, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult)
	deregisterConnection(connID int)
	refreshConnections(identity connectionIdentity, expiry time.Time, refreshed HandlerContext) int
	notifyUpdate(update *protos.PushUpdates, scope string)
	shutdown(ctx context.Context)
	shutdownOwner(ctx context.Context, owner Transport)
	shutdownConnection(ctx context.Context, connection *Connection)
	connectionCount() int
}

// CloseReason reports why the queue closed this connection. Read it after Done
// is closed: the queue writes the reason before closing Done
func (c *Connection) CloseReason() ConnectionCloseReason {
	return c.closeReason
}

// expiryReached reports whether now is at or past expiry. A zero expiry never expires.
func expiryReached(expiry, now time.Time) bool {
	return !expiry.IsZero() && !now.Before(expiry)
}

// expiredAtWithMutexHeld reports whether now is at or past the connection's
// effective expiry. A zero expiry never expires. The caller must hold cq.mu,
// which guards c.expiry.
func (c *Connection) expiredAtWithMutexHeld(now time.Time) bool {
	return expiryReached(c.expiry, now)
}

// recordCloseReason records reason if the connection is not already closing.
// The caller must hold cq.mu. It returns false when a reason was already set.
func (c *Connection) recordCloseReason(reason ConnectionCloseReason) bool {
	if c.closeReason != CloseReasonNone {
		return false
	}
	c.closeReason = reason
	return true
}

var _ connectionQueueInterface = (*connectionQueue)(nil)

type connectionQueueOptions func(*connectionQueue)

func withClock(now func() time.Time) connectionQueueOptions {
	return func(cq *connectionQueue) {
		cq.now = now
	}
}

func withExpirySweepInterval(interval time.Duration) connectionQueueOptions {
	return func(cq *connectionQueue) {
		cq.expirySweepInterval = interval
	}
}

func withExpiryGracePeriod(gracePeriod time.Duration) connectionQueueOptions {
	return func(cq *connectionQueue) {
		cq.expiryGracePeriod = gracePeriod
	}
}

// newConnectionQueue creates a new connection queue for streaming connections.
// maxConnections sets the limit on simultaneous connections (0 = unlimited).
func newConnectionQueue(maxConnections int, log *slog.Logger) connectionQueueInterface {
	return newConnectionQueueWithOptions(maxConnections, log)
}

func newConnectionQueueWithOptions(maxConnections int, log *slog.Logger, options ...connectionQueueOptions) connectionQueueInterface {
	cq := &connectionQueue{
		connections:          make(map[int]*Connection),
		maxConnections:       maxConnections,
		now:                  time.Now,
		expirySweepInterval:  defaultExpirySweepInterval,
		expiryGracePeriod:    defaultExpiryGracePeriod,
		expirySweeperStopped: make(chan struct{}),
		expirySweeperDone:    make(chan struct{}),
	}
	if log == nil {
		cq.log = slog.New(slog.DiscardHandler)
	} else {
		cq.log = log.With("component", "connection-queue")
	}

	cq.cond = sync.NewCond(&cq.mu)
	for _, opt := range options {
		if opt == nil {
			continue
		}
		opt(cq)
	}

	return cq
}

// setConnectionExpiry sets the expiry time for a connection.
// Use if cq.mu is not already held at the call site. Using this function while holding the
// mutex can lead to deadlocks
func (cq *connectionQueue) setConnectionExpiry(conn *Connection, expiry time.Time) bool {
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return cq.setConnectionExpiryWithMutexHeld(conn, expiry)
}

// getConnectionExpiry returns the connection's current expiry. A zero time means
// the connection never expires. It takes cq.mu so do not call it with the
// mutex already held
func (cq *connectionQueue) getConnectionExpiry(conn *Connection) time.Time {
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return conn.expiry
}

// setConnectionExpiryWithMutexHeld sets the expiry time for a connection.
// The caller must hold cq.mu. If cq.mu is not held at the call site, use SetConnectionExpiry instead.
// Using this function without holding the mutex can lead to race conditions.
func (cq *connectionQueue) setConnectionExpiryWithMutexHeld(conn *Connection, expiry time.Time) bool {

	// Checks if the connection is registered and not already closing
	if registered, ok := cq.connections[conn.ID]; !ok || registered != conn {
		return false
	}

	if conn.CloseReason() != CloseReasonNone {
		return false
	}

	conn.expiry = expiry
	if !expiry.IsZero() {
		// This is the only place an expiry is written, so it is also the only
		// place the sweeper needs to be started from. Start it the first time
		// it is needed. cq.mu is held, which guards shuttingDown and
		// expirySweeperStarted. Refusing to start once the queue is shutting
		// down is what lets shutdown know no sweeper can appear after it has
		// looked.
		if !cq.expirySweeperStarted && !cq.shuttingDown && cq.expirySweepInterval > 0 {
			cq.expirySweeperStarted = true
			go cq.expirySweepLoop()
		}
	}
	return true
}

// setMaxConnections updates the maximum number of connections allowed (0 = unlimited).
func (cq *connectionQueue) setMaxConnections(max int) {
	cq.mu.Lock()
	defer cq.mu.Unlock()
	cq.maxConnections = max
}

// registerConnection creates a new connection and returns its ID and connection.
// Returns (-1, nil) if server is shutting down or max connections reached.
func (cq *connectionQueue) registerOwnedConnection(owner Transport, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult) {
	cq.mu.Lock()
	defer cq.mu.Unlock()

	if cq.shuttingDown {
		return nil, StatusWithCode(StatusCodeInternal, "Server is shutting down")
	}

	// Check if the token has expired already
	expiry := handlerContext.tokenExpiry
	identity := handlerContext.identity
	handlerContext.tokenExpiry = time.Time{} // clear the token expiry to avoid keeping duplicates
	handlerContext.identity = connectionIdentity{}
	if expiryReached(expiry, cq.now()) {
		return nil, StatusWithCode(StatusCodeUnauthenticated, "Token expired")
	}

	if cq.maxConnections > 0 && len(cq.connections) >= cq.maxConnections {
		return nil, StatusWithCode(StatusCodeResourceExhausted, "Maximum connections reached")
	}

	cq.nextConnID++
	conn := &Connection{
		ID:             cq.nextConnID,
		Updates:        make(chan *protos.PushUpdates, 100),
		Done:           make(chan struct{}),
		HandlerContext: handlerContext,
		owner:          owner,
		identity:       identity,
	}
	cq.connections[cq.nextConnID] = conn
	cq.setConnectionExpiryWithMutexHeld(conn, expiry)

	// send the initial update if provided
	if initialUpdate != nil {
		select {
		case conn.Updates <- initialUpdate:
		default:
			cq.log.Warn("Streaming channel full, dropping initial update", "connID", cq.nextConnID)
		}
	}
	cq.log.Info("Streaming connection registered", "connID", cq.nextConnID, "total", len(cq.connections))
	return conn, StatusWithCode(StatusCodeOk, "Connection registered successfully")
}

// deregisterConnection removes a connection from the queue.
// Safe to call multiple times for the same connID.
func (cq *connectionQueue) deregisterConnection(connID int) {
	cq.mu.Lock()
	defer cq.mu.Unlock()

	if conn, ok := cq.connections[connID]; ok {
		delete(cq.connections, connID)
		conn.HandlerContext.release()
		cq.cond.Broadcast()
		cq.log.Info("Streaming connection unregistered", "connID", connID, "remaining", len(cq.connections))
	}
}

// refreshConnections extends the life of every live connections whose identity matches the provided identity
// and returns how many connections were refreshed. The tokens of the refreshed connections are updated
// with the new token and write scopes
func (cq *connectionQueue) refreshConnections(identity connectionIdentity, expiry time.Time, refreshed HandlerContext) int {

	if identity == (connectionIdentity{}) {
		return 0
	}

	cq.mu.Lock()
	defer cq.mu.Unlock()

	// Does not refresh if the queue is shutting down
	if cq.shuttingDown {
		return 0
	}

	now := cq.now()
	matched := 0
	for _, conn := range cq.connections {
		if conn.identity != identity {
			continue
		}

		// Expired connection
		if !conn.expiry.IsZero() && !now.Before(conn.expiry) {
			continue
		}

		// Set the new expiry
		if !cq.setConnectionExpiryWithMutexHeld(conn, expiry) {
			continue
		}

		// Update handler context
		conn.HandlerContext.Token = refreshed.Token
		conn.HandlerContext.readScopes = refreshed.readScopes
		conn.HandlerContext.writeScopes = refreshed.writeScopes
		matched++
	}
	return matched
}

// notifyUpdate sends a PushUpdates message to all connected clients.
// Called when a value changes (by client or server) to propagate
// the update to all streaming subscribers.
func (cq *connectionQueue) notifyUpdate(update *protos.PushUpdates, scope string) {
	cq.mu.Lock()
	defer cq.mu.Unlock()

	now := cq.now()
	for connID, conn := range cq.connections {
		// Skip connections that are already closing (Done is closed or about to
		// be) and connections whose expiry has passed but that the sweeper has
		// not reached yet.
		if conn.CloseReason() != CloseReasonNone || conn.expiredAtWithMutexHeld(now) {
			continue
		}
		if isValueUpdate(update) && scope != "" && !conn.HandlerContext.HasReadScope(scope) {
			continue
		}
		select {
		case conn.Updates <- update:
		default:
			cq.log.Warn("Streaming channel full, dropping update", "connID", connID)
		}
	}
}

func isValueUpdate(update *protos.PushUpdates) bool {
	if update == nil {
		return false
	}
	_, ok := update.Kind.(*protos.PushUpdates_Value)
	return ok
}

func (cq *connectionQueue) expirySweepLoop() {
	defer close(cq.expirySweeperDone)

	ticker := time.NewTicker(cq.expirySweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-cq.expirySweeperStopped:
			return
		case <-ticker.C:
			cq.sweepExpiredConnections()
		}
	}

}

func (cq *connectionQueue) sweepExpiredConnections() int {
	now := cq.now()

	// Find all expired connections and mark them for cleanup
	cq.mu.Lock()
	var expiredConnections []*Connection
	if !cq.shuttingDown {
		for _, conn := range cq.connections {
			if !conn.expiredAtWithMutexHeld(now) {
				continue
			}

			if !conn.recordCloseReason(CloseReasonExpired) {
				continue
			}

			expiredConnections = append(expiredConnections, conn)
			cq.expiryCleanupWg.Add(1)
		}
	}
	cq.mu.Unlock()

	for _, conn := range expiredConnections {
		go func(c *Connection) {
			defer cq.expiryCleanupWg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), cq.expiryGracePeriod)
			defer cancel()
			cq.shutdownConnection(ctx, c)
		}(conn)
	}

	return len(expiredConnections)
}

// shutdown signals all connections to stop and waits for them to deregister.
// Each connection's goroutine will receive the signal via the Done channel,
// exit its event loop, and deregister itself.
func (cq *connectionQueue) shutdown(ctx context.Context) {
	cq.mu.Lock()
	cq.shuttingDown = true
	sweeperStarted := cq.expirySweeperStarted
	conns := make([]*Connection, 0, len(cq.connections))
	for _, conn := range cq.connections {
		conns = append(conns, conn)
	}
	cq.mu.Unlock()

	// Stop the sweeper if it was started and wait for it to exit. If it was
	// never started there is no loop to close expirySweeperDone, so close it here.
	cq.stopOnce.Do(func() {
		close(cq.expirySweeperStopped)
		if !sweeperStarted {
			close(cq.expirySweeperDone)
		}
	})
	<-cq.expirySweeperDone

	var wg sync.WaitGroup
	for _, conn := range conns {
		wg.Add(1)
		go func(c *Connection) {
			defer wg.Done()
			cq.shutdownConnection(ctx, c)
		}(conn)
	}
	wg.Wait()
	cq.expiryCleanupWg.Wait()

	cq.log.Info("All streaming connections shut down")
}

// shutdownOwner signals all connections owned by the specified owner to stop and waits for them to deregister.
func (cq *connectionQueue) shutdownOwner(ctx context.Context, owner Transport) {
	cq.mu.Lock()
	var ownerConns []*Connection
	for _, conn := range cq.connections {
		if conn.owner == owner {
			ownerConns = append(ownerConns, conn)
		}
	}
	cq.mu.Unlock()

	var wg sync.WaitGroup
	for _, conn := range ownerConns {
		wg.Add(1)
		go func(c *Connection) {
			defer wg.Done()
			cq.shutdownConnection(ctx, c)
		}(conn)
	}
	wg.Wait()
}

func (cq *connectionQueue) shutdownConnection(ctx context.Context, connection *Connection) {
	cq.mu.Lock()
	defer cq.mu.Unlock()

	// notify the connection to shut down by closing its Done channel
	connection.recordCloseReason(CloseReasonShutdown)
	select {
	case <-connection.Done:
	default:
		close(connection.Done)
	}

	// make a watchdog goroutine to force close the connection if it doesn't shut down gracefully within the context deadline
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cq.mu.Lock()
			defer cq.mu.Unlock()

			if registered, ok := cq.connections[connection.ID]; !ok || registered != connection {
				return // the connection has been deregistered since the watchdog goroutine was started
			}

			cq.log.Warn("Connection did not shut down gracefully, forcing close", "connID", connection.ID)
			delete(cq.connections, connection.ID)
			connection.HandlerContext.release()
			cq.cond.Broadcast()
		case <-done:
		}
	}()

	// wait for the connection to deregister itself
	for {
		if _, ok := cq.connections[connection.ID]; !ok {
			close(done)
			break
		}
		// friendly reminder that cond.Wait releases the lock while waiting and re-acquires it when signaled, so this loop will wake up whenever a connection is deregistered and check if it's this one
		cq.cond.Wait()
	}
}

// connectionCount returns the number of active connections.
func (cq *connectionQueue) connectionCount() int {
	cq.mu.Lock()
	defer cq.mu.Unlock()
	return len(cq.connections)
}

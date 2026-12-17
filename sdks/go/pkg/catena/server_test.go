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
 * @brief Test for the Catena SDK server.
 * @file server_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Christian Twarog (christian.twarog@rossvideo.com)
 * @author Nelson Daniels (nelson.daniels@rossvideo.com)
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-14
 */

package catena

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
	"google.golang.org/protobuf/proto"
)

// make sure all endpoint types are covered by the String() method,
// and that none of them return "Unknown" which is the default for unrecognized values.
func TestEndpointType_String(t *testing.T) {
	for e := range endpointTypeMax {
		name := e.String()
		if name == "Unknown" {
			t.Errorf("found endpoint type not covered by String(): %d", e)
		}
	}
}

// just to fill in coverage
func TestEndpointType_String_Unknown(t *testing.T) {
	endpoint := EndpointType(9999) // deliberately invalid
	if endpoint.String() != "Unknown" {
		t.Errorf("expected String() to return 'Unknown' for invalid endpoint type, got %q", endpoint.String())
	}
}

// assertAllEndpointsCovered fails if any EndpointType is neither exercised by
// the test (covered) nor deliberately declared out of scope (excluded). This
// forces a new endpoint to be consciously handled: either add it to the table
// or exclude it with a reason at the call site. The helper stays generic - it
// has no knowledge of which endpoints are special.
func assertAllEndpointsCovered(t *testing.T, covered []EndpointType, excluded ...EndpointType) {
	t.Helper()
	for e := range endpointTypeMax {
		if slices.Contains(covered, e) || slices.Contains(excluded, e) {
			continue
		}
		t.Errorf("endpoint %v (%d) is neither covered nor explicitly excluded by this test", e, int(e))
	}
	// Guard against stale exclusions: an endpoint that is both covered and
	// excluded, or excluded but no longer a real endpoint, signals the call
	// site drifted and should be cleaned up.
	for _, e := range excluded {
		if slices.Contains(covered, e) {
			t.Errorf("endpoint %v (%d) is both covered and excluded; drop the exclusion", e, int(e))
		}
		if e >= endpointTypeMax {
			t.Errorf("excluded endpoint %d is not a valid EndpointType", int(e))
		}
	}
}

func makeTestJwtToken(t *testing.T, scopes []string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub":   "test-user",
		"azp":   "test-client",
		"scope": strings.Join(scopes, " "),
	})
	signedToken, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("Failed to sign JWT token: %v", err)
	}
	return signedToken
}

const validTestJWT = "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ0ZXN0LXVzZXIiLCJhenAiOiJ0ZXN0LWNsaWVudCIsInNjb3BlIjoicmVhZCB3cml0ZSBhbGwgc3QyMTM4Om9wOncifQ."
const validTestJWTWithoutExecuteCommandScope = "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ0ZXN0LXVzZXIiLCJhenAiOiJ0ZXN0LWNsaWVudCIsInNjb3BlIjoicmVhZCB3cml0ZSBhbGwifQ."
const validTestJWTWithCfgScope = "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ0ZXN0LXVzZXIiLCJhenAiOiJ0ZXN0LWNsaWVudCIsInNjb3BlIjoic3QyMTM4OmNmZyJ9."

func newTestServer(t *testing.T, authzEnabled bool) *server {
	t.Helper()

	srv, err := NewServer(ServerOptions{
		MaxConnections: 100,
		AuthzEnabled:   authzEnabled,
		JwtOptions: JwtValidationOptions{
			// leave everything else unset for testing which will disable all claims checking
			InsecureSkipSignatureValidation: true, // skip signature validation for testing
		},
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	return srv.(*server)
}

func validTestTransportContext(metadata map[string][]string) TransportContext {
	return TransportContext{
		AccessToken: validTestJWT,
		Metadata:    metadata,
	}
}

// admTestTransportContext returns a context whose token carries the adm write
// scope, required by the language-pack create/update/delete operations.
func admTestTransportContext(t *testing.T) TransportContext {
	return TransportContext{AccessToken: makeTestJwtToken(t, []string{st2138.ScopeAdm + ":w"})}
}

func TestServer_DefaultLogger_Silent(t *testing.T) {
	defaultLogger := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })

	srv, err := NewServer(ServerOptions{AuthzEnabled: false})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	srv.StartHeartbeat(10 * time.Millisecond)
	srv.StopHeartbeat()

	if buf.Len() != 0 {
		t.Fatalf("Silent Logger must not write to slog.Default(), got %s", buf.String())
	}
}

func TestServer_InjectedLogger(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	srv, err := NewServer(ServerOptions{
		AuthzEnabled: false,
		Logger:       log,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	srv.StartHeartbeat(10 * time.Millisecond)
	srv.StopHeartbeat()

	out := buf.String()
	if !strings.Contains(out, `"msg":"Heartbeat started"`) {
		t.Fatalf("expected heartbeat lifecycle log, got %s", out)
	}
}

func TestServer_IsDev(t *testing.T) {
	for _, isDev := range []bool{true, false} {
		t.Run(fmt.Sprintf("IsDev=%v", isDev), func(t *testing.T) {
			srv, err := NewServer(ServerOptions{IsDev: isDev})
			if err != nil {
				t.Fatalf("NewServer() error = %v", err)
			}
			// cast srv to *server to access IsDev() method
			s := srv.(*server)
			if s.IsDev() != isDev {
				t.Errorf("expected IsDev() to return %v for server created with IsDev: %v", isDev, isDev)
			}
		})
	}
}

func TestServer_ParseToken(t *testing.T) {
	t.Run("ParsesTokenAndScopes", func(t *testing.T) {
		srv := newTestServer(t, true)
		ctx := HandlerContext{authzEnabled: true}
		status := srv.parseToken(&ctx, "Bearer "+validTestJWT)

		if status.Code != StatusCodeOk {
			t.Fatalf("expected OK status, got %v", status)
		}
		if ctx.Token == nil {
			t.Fatal("expected parsed JWT token")
		}
		if ctx.Token.Raw != validTestJWT {
			t.Errorf("expected token raw value %q, got %q", validTestJWT, ctx.Token.Raw)
		}
		if ctx.identity == (connectionIdentity{}) {
			t.Error("expected connection identity to be derived from the token")
		}
		if !ctx.HasReadScope("all") {
			t.Errorf("expected parsed token read scopes to include all, got %v", ctx.readScopes)
		}
		if !ctx.HasReadScope("read") || !ctx.HasReadScope("write") {
			t.Errorf("expected parsed token read scopes to include read and write, got %v", ctx.readScopes)
		}
		if !ctx.HasReadScope(st2138.ScopeOp) {
			t.Errorf("expected parsed token read scopes to include %s, got %v", st2138.ScopeOp, ctx.readScopes)
		}
		if !ctx.HasWriteScope(st2138.ScopeOp) {
			t.Errorf("expected parsed token write scopes to include %s, got %v", st2138.ScopeOp, ctx.writeScopes)
		}
		if ctx.HasWriteScope("write") {
			t.Errorf("expected non-:w scope to be read-only, got %v", ctx.writeScopes)
		}
		if !ctx.HasAnyWriteScope() {
			t.Errorf("expected parsed token scopes to satisfy write access, got %v", ctx.writeScopes)
		}
		if !ctx.HasAnyReadScope() {
			t.Errorf("expected parsed token scopes to satisfy read access, got %v", ctx.readScopes)
		}
	})

	// just to fill in coverage
	t.Run("NilValidator", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.jwtValidator = nil // simulate a nil validator
		status := srv.parseToken(&HandlerContext{}, validTestTransportContext(nil).AccessToken)
		if status.Code != StatusCodeUnauthenticated {
			t.Fatalf("expected UNAUTHENTICATED status, got %v", status)
		}
	})

	t.Run("InvalidAccessToken", func(t *testing.T) {
		srv := newTestServer(t, true)

		tests := []struct {
			name        string
			accessToken string
		}{
			{name: "missing", accessToken: ""},
			{name: "malformed", accessToken: "not-a-jwt"},
			{name: "no identity", accessToken: "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzY29wZSI6InN0MjEzODptb24ifQ."}, // valid and scopes but does not carry sid, sub or client id
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				metadata := map[string][]string{"k": {"v"}}
				ctx := HandlerContext{Metadata: metadata, authzEnabled: true}
				status := srv.parseToken(&ctx, tt.accessToken)
				if status.Code != StatusCodeUnauthenticated {
					t.Fatalf("expected UNAUTHENTICATED, got %v", status)
				}
				if ctx.Token != nil || ctx.readScopes != nil || ctx.writeScopes != nil || ctx.identity != (connectionIdentity{}) {
					t.Fatalf("expected no token, scopes or identity on parse failure, got %+v", ctx)
				}
				if len(ctx.Metadata) != 1 || !ctx.authzEnabled {
					t.Fatalf("expected handler context to be unchanged on parse failure, got %+v", ctx)
				}
			})
		}
	})
}

type stubTransport struct {
	tb         testing.TB
	startFn    func(context.Context, ServerRuntime) error
	shutdownFn func(context.Context) error
}

var _ Transport = (*stubTransport)(nil)

func (s *stubTransport) Start(ctx context.Context, runtime ServerRuntime) error {
	if s.startFn != nil {
		return s.startFn(ctx, runtime)
	}
	s.tb.Fatalf("Start called on stubTransport without startFn defined")
	return nil
}

func (s *stubTransport) Shutdown(ctx context.Context) error {
	if s.shutdownFn != nil {
		return s.shutdownFn(ctx)
	}
	s.tb.Fatalf("Shutdown called on stubTransport without shutdownFn defined")
	return nil
}

func TestServer_BoundedShutdownContext_NilParent(t *testing.T) {
	srv := newTestServer(t, true)
	srv.maxShutdownWait = 100 * time.Millisecond

	// make a nil context so we don't get warnings from editors about passing nil
	// contexts. The server should handle this gracefully and not panic.
	// Very cool that editors can do that, but we want to test it here.
	var nilCtx context.Context
	ctx, cancel := srv.boundedShutdownContext(nilCtx)
	defer cancel()

	if ctx == nil {
		t.Fatal("expected non-nil shutdown context")
	}

	assertContextDeadlineWithin(t, ctx, srv.maxShutdownWait)
	if err := ctx.Err(); err != nil {
		t.Fatalf("expected active shutdown context, got %v", err)
	}
}

func TestServer_BoundedShutdownContext_NoWait(t *testing.T) {
	srv := newTestServer(t, true)
	srv.maxShutdownWait = 0 // disabled

	parent := context.Background()
	ctx, cancel := srv.boundedShutdownContext(parent)
	defer cancel()

	if ctx != parent {
		t.Fatal("expected parent context to be returned unchanged when maxShutdownWait <= 0")
	}
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("expected no deadline on returned context when maxShutdownWait <= 0")
	}
}

func TestServer_Shutdown_CallsShutdown(t *testing.T) {
	called := false

	srv := newTestServer(t, true)
	srv.maxShutdownWait = 100 * time.Millisecond
	srv.connectionQueue = &stubConnectionQueue{
		shutdownFn: func(ctx context.Context) {
			called = true
			assertContextDeadlineWithin(t, ctx, srv.maxShutdownWait)
		},
	}

	srv.Shutdown(context.Background())
	if !called {
		t.Error("expected shutdown to call shutdown on connection queue")
	}
}

func TestServer_RegisterTransport_Normal(t *testing.T) {
	called := false
	srv := newTestServer(t, true)

	// server starts with new transports
	if len(srv.transports) != 0 {
		t.Errorf("expected 0 transports, got %d", len(srv.transports))
	}

	err := srv.RegisterTransport(&stubTransport{
		tb: t,
		startFn: func(ctx context.Context, runtime ServerRuntime) error {
			called = true
			if ctx == nil {
				t.Error("expected non-nil context")
			}
			if runtime != srv {
				t.Errorf("expected runtime to be the server, got %v", runtime)
			}
			return nil
		},
	})

	// now there should be one transport registered
	if len(srv.transports) != 1 {
		t.Errorf("expected 1 transport, got %d", len(srv.transports))
	}

	if !called {
		t.Error("expected Start to be called on transport")
	}
	if err != nil {
		t.Errorf("expected no error from RegisterTransport, got %v", err)
	}
}

func TestServer_RegisterTransport_Nil(t *testing.T) {
	srv := newTestServer(t, true)

	err := srv.RegisterTransport(nil)

	if err == nil {
		t.Error("expected error when registering nil transport, got nil")
	}
}

func TestServer_RegisterTransport_StartupError(t *testing.T) {
	expectedError := fmt.Errorf("expected startup error")
	srv := newTestServer(t, true)
	err := srv.RegisterTransport(&stubTransport{
		tb: t,
		startFn: func(ctx context.Context, runtime ServerRuntime) error {
			return expectedError
		},
	})

	if err != expectedError {
		t.Errorf("expected error %v from transport startup, got %v", expectedError, err)
	}
	if len(srv.transports) != 0 {
		t.Errorf("expected 0 transports to be registered on startup error, got %d", len(srv.transports))
	}
}

func TestServer_RegisterTransport_Shutdown(t *testing.T) {
	srv := newTestServer(t, true)

	// Simulate server shutdown
	srv.shutdown = true

	err := srv.RegisterTransport(&stubTransport{})

	if !errors.Is(err, ErrServerStopped) {
		t.Errorf("expected ErrServerStopped, got %v", err)
	}
}

func TestServer_DeregisterTransport_Normal(t *testing.T) {
	called := false
	shutdownCalled := false
	// not really an error just testing that the Start function is called and
	// its return value is passed through correctly
	expectedError := fmt.Errorf("expected error")
	srv := newTestServer(t, true)
	srv.maxShutdownWait = 100 * time.Millisecond
	transport := &stubTransport{
		tb: t,
		shutdownFn: func(ctx context.Context) error {
			called = true
			assertContextDeadlineWithin(t, ctx, srv.maxShutdownWait)
			return expectedError
		},
	}
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		shutdownOwnerFn: func(ctx context.Context, gotOwner any) {
			shutdownCalled = true
			if gotOwner != transport {
				t.Errorf("expected shutdownOwner to be called with the transport as owner, got %v", gotOwner)
			}
			assertContextDeadlineWithin(t, ctx, srv.maxShutdownWait)
		},
	}

	srv.transports = append(srv.transports, transport)

	err := srv.DeregisterTransport(context.Background(), transport)

	if err != expectedError {
		t.Errorf("expected error %v from transport shutdown, got %v", expectedError, err)
	}
	if !called {
		t.Error("expected Shutdown to be called on transport")
	}
	if len(srv.transports) != 0 {
		t.Errorf("expected 0 transports after deregistration, got %d", len(srv.transports))
	}
	if !shutdownCalled {
		t.Error("expected shutdownOwner to be called on connection queue")
	}
}

func TestServer_DeregisterTransport_NotFound(t *testing.T) {
	srv := newTestServer(t, true)

	// Simulate deregistering a transport that was never registered
	err := srv.DeregisterTransport(context.Background(), &stubTransport{tb: t})

	if err != nil {
		t.Errorf("expected no error when deregistering non-existent transport, got %v", err)
	}
}

func TestServer_DeregisterTransport_Shutdown(t *testing.T) {
	srv := newTestServer(t, true)

	// Simulate server shutdown
	srv.shutdown = true

	err := srv.DeregisterTransport(context.Background(), &stubTransport{tb: t})

	// this isn't an error
	if err != nil {
		t.Errorf("expected no error when deregistering transport during shutdown, got %v", err)
	}
}

func TestServer_Wait(t *testing.T) {
	srv := newTestServer(t, true)

	// Wait should block until shutdown is called
	done := make(chan struct{})
	go func() {
		srv.Wait()
		close(done)
	}()

	// Wait should not return until shutdown is called
	select {
	case <-done:
		t.Error("expected Wait to block until shutdown, but it returned early")
	default:
	}

	srv.Shutdown(context.Background())

	select {
	case <-done:
		// success
	case <-time.After(time.Second):
		t.Error("expected Wait to return after shutdown, but it timed out")
	}
}

func TestServer_Wait_MultipleCalls(t *testing.T) {
	srv := newTestServer(t, true)

	// Call Wait multiple times; they should all return after shutdown
	done1 := make(chan struct{})
	done2 := make(chan struct{})
	go func() {
		srv.Wait()
		close(done1)
	}()
	go func() {
		srv.Wait()
		close(done2)
	}()

	srv.Shutdown(context.Background())

	select {
	case <-done1:
		// success
	case <-time.After(time.Second):
		t.Error("expected first Wait to return after shutdown, but it timed out")
	}

	select {
	case <-done2:
		// success
	case <-time.After(time.Second):
		t.Error("expected second Wait to return after shutdown, but it timed out")
	}
}

func TestServer_Shutdown_Idempotent(t *testing.T) {
	srv := newTestServer(t, true)

	// register a transport that simulates a long shutdown to test that multiple calls to Shutdown don't cause issues
	srv.RegisterTransport(&stubTransport{
		startFn: func(ctx context.Context, runtime ServerRuntime) error {
			return nil
		},
		shutdownFn: func(ctx context.Context) error {
			return fmt.Errorf("expected error")
		},
	})

	// Call Shutdown multiple times; it should not cause errors
	srv.Shutdown(context.Background())
	srv.Shutdown(context.Background())

	// If we reach this point without panicking or erroring, the test passes
}

func TestServer_RealRegisterHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		notifyCalled := 0
		srv := newTestServer(t, true)
		srv.connectionQueue = &stubConnectionQueue{
			tb: t,
			notifyFn: func(update *protos.PushUpdates, scope string) {
				notifyCalled++
				if !proto.Equal(update, &protos.PushUpdates{
					Kind: &protos.PushUpdates_SlotsAdded{
						SlotsAdded: &protos.SlotList{
							Slots: []uint32{22},
						},
					},
				}) {
					t.Errorf("expected slots_added update for slot 22, got %v", update)
				}
				if scope != "" {
					// scope should be empty for slots_added notification
					// because slots_added is not a scope-based notification
					t.Errorf("expected empty scope for slots_added notification, got %q", scope)
				}
			}}
		storeCalled := 0
		srv.realRegisterHandler(22, func() {
			storeCalled++
			if _, exists := srv.slots[22]; exists {
				t.Error("expected store to run before slot was registered in server slots")
			}
		})
		if notifyCalled != 1 {
			t.Errorf("expected notify function to be called once during registration, got %d", notifyCalled)
		}
		if storeCalled != 1 {
			t.Errorf("expected store function to be called once during registration, got %d", storeCalled)
		}
		if _, exists := srv.slots[22]; !exists {
			t.Error("expected slot 22 to be registered in server slots")
		}
	})

	t.Run("DuplicateSlot", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.connectionQueue = &stubConnectionQueue{
			tb: t,
			notifyFn: func(update *protos.PushUpdates, scope string) {
				t.Error("expected no notify function to be called for duplicate slot registration")
			},
		}
		srv.slots[22] = struct{}{} // pre-register slot 22 to simulate duplicate
		storeCalled := 0
		srv.realRegisterHandler(22, func() {
			storeCalled++
		})
		// make sure store is still called
		if storeCalled != 1 {
			t.Errorf("expected store function to be called once during registration, got %d", storeCalled)
		}
	})
}

func TestServer_RegisterEndpoint(t *testing.T) {
	// Each Register* method delegates to s.registerHandlerFn and stores its
	// handler in a specific map. register calls the method under test with a
	// stub handler (never invoked); has reports whether that handler landed in
	// the correct map for the slot. endpoint records which EndpointType the
	// handler serves so assertAllEndpointsCovered can prove every endpoint has a
	// registration path; notAnEndpoint opts a case out of that accounting for
	// handlers (like heartbeat) that are registered per-slot but are not
	// EndpointTypes.
	tests := []struct {
		name          string
		endpoint      EndpointType
		notAnEndpoint bool
		register      func(srv *server, slot uint16)
		has           func(srv *server, slot uint16) bool
	}{
		{
			endpoint: EndpointGetDevice,
			register: func(srv *server, slot uint16) {
				srv.RegisterGetDeviceHandler(slot, func(HandlerContext, GetDeviceRequest, DeviceStream) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.getDeviceHandlers[slot] != nil },
		},
		{
			endpoint: EndpointGetValue,
			register: func(srv *server, slot uint16) {
				srv.RegisterGetValueHandler(slot, func(HandlerContext, GetValueRequest) (st2138.Value, StatusResult) {
					return Reply(st2138.Value{})
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.getValueHandlers[slot] != nil },
		},
		{
			endpoint: EndpointSetValue,
			register: func(srv *server, slot uint16) {
				srv.RegisterSetValueHandler(slot, func(HandlerContext, SetValueRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.setValueHandlers[slot] != nil },
		},
		{
			endpoint: EndpointGetComponent,
			register: func(srv *server, slot uint16) {
				srv.RegisterGetComponentHandler(slot, func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
					return Reply(st2138.ParamComponent{})
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.getComponentHandlers[slot] != nil },
		},
		{
			endpoint: EndpointReadAsset,
			register: func(srv *server, slot uint16) {
				srv.RegisterReadAssetHandler(slot, func(HandlerContext, ReadAssetRequest, Stream[st2138.Asset]) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.readAssetHandlers[slot] != nil },
		},
		{
			endpoint: EndpointCreateAsset,
			register: func(srv *server, slot uint16) {
				srv.RegisterCreateAssetHandler(slot, func(HandlerContext, CreateAssetRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.createAssetHandlers[slot] != nil },
		},
		{
			endpoint: EndpointUpdateAsset,
			register: func(srv *server, slot uint16) {
				srv.RegisterUpdateAssetHandler(slot, func(HandlerContext, UpdateAssetRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.updateAssetHandlers[slot] != nil },
		},
		{
			endpoint: EndpointDeleteAsset,
			register: func(srv *server, slot uint16) {
				srv.RegisterDeleteAssetHandler(slot, func(HandlerContext, DeleteAssetRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.deleteAssetHandlers[slot] != nil },
		},
		{
			endpoint: EndpointExecuteCommand,
			register: func(srv *server, slot uint16) {
				srv.RegisterExecuteCommandHandler(slot, func(HandlerContext, ExecuteCommandRequest, Stream[st2138.CommandResponse]) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.executeCommandHandlers[slot] != nil },
		},
		{
			endpoint: EndpointParamInfo,
			register: func(srv *server, slot uint16) {
				srv.RegisterParamInfoHandler(slot, func(HandlerContext, ParamInfoRequest, Stream[st2138.ParamInfo]) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.paramInfoHandlers[slot] != nil },
		},
		{
			endpoint: EndpointListLanguages,
			register: func(srv *server, slot uint16) {
				srv.RegisterListLanguagesHandler(slot, func(HandlerContext, ListLanguagesRequest) ([]string, StatusResult) {
					return []string{}, StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.listLanguagesHandlers[slot] != nil },
		},
		{
			endpoint: EndpointReadLanguagePack,
			register: func(srv *server, slot uint16) {
				srv.RegisterReadLanguagePackHandler(slot, func(HandlerContext, ReadLanguagePackRequest) (LanguagePack, StatusResult) {
					return LanguagePack{}, StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.readLanguagePackHandlers[slot] != nil },
		},
		{
			endpoint: EndpointCreateLanguagePack,
			register: func(srv *server, slot uint16) {
				srv.RegisterCreateLanguagePackHandler(slot, func(HandlerContext, CreateLanguagePackRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.createLanguagePackHandlers[slot] != nil },
		},
		{
			endpoint: EndpointUpdateLanguagePack,
			register: func(srv *server, slot uint16) {
				srv.RegisterUpdateLanguagePackHandler(slot, func(HandlerContext, UpdateLanguagePackRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.updateLanguagePackHandlers[slot] != nil },
		},
		{
			endpoint: EndpointDeleteLanguagePack,
			register: func(srv *server, slot uint16) {
				srv.RegisterDeleteLanguagePackHandler(slot, func(HandlerContext, DeleteLanguagePackRequest) StatusResult {
					return StatusWithCode(StatusCodeOk, "")
				})
			},
			has: func(srv *server, slot uint16) bool { return srv.deleteLanguagePackHandlers[slot] != nil },
		},
		{
			name:          "HeartbeatHandler",
			notAnEndpoint: true, // heartbeat is a server-driven timer, not an EndpointType
			register: func(srv *server, slot uint16) {
				srv.RegisterHeartbeatHandler(slot, func(uint16) {})
			},
			has: func(srv *server, slot uint16) bool { return srv.heartbeatHandlers[slot] != nil },
		},
	}

	// Every EndpointType must have a Register* path exercised above.
	// EndpointGetSlots, EndpointConnect and EndpointRefreshToken are
	// server-driven endpoints with no per-slot Register* method, so they are
	// explicitly out of scope here.
	covered := make([]EndpointType, 0, len(tests))
	for _, tt := range tests {
		if tt.notAnEndpoint {
			continue
		}
		covered = append(covered, tt.endpoint)
	}
	assertAllEndpointsCovered(t, covered, EndpointGetSlots, EndpointConnect, EndpointRefreshToken)

	for _, tt := range tests {
		var name string
		if tt.notAnEndpoint {
			name = tt.name
		} else {
			name = tt.endpoint.String()
		}
		t.Run(name, func(t *testing.T) {
			srv := newTestServer(t, true)
			var gotSlot uint16
			called := 0
			srv.registerHandlerFn = func(slot uint16, store func()) {
				called++
				gotSlot = slot
				// call the provided store to simulate storing the handler
				store()
			}

			const slot = 42
			tt.register(srv, slot)

			if called != 1 {
				t.Fatalf("expected registerHandlerFn to be called once, but it was called %d times", called)
			}
			if gotSlot != slot {
				t.Errorf("expected slot %d, got %d", slot, gotSlot)
			}
			if !tt.has(srv, slot) {
				t.Errorf("expected handler to be registered for slot %d in the correct map", slot)
			}
		})
	}
}

// TestServer_RequestContext proves the merged request context is done when
// either parent finishes (server shutdown or the transport's request context)
// or when the returned stop func is called - and that cancelling the derived
// context never cancels either parent.
func TestServer_RequestContext(t *testing.T) {

	t.Run("ServerShutdownCancels", func(t *testing.T) {
		srv := newTestServer(t, true)
		reqCtx := t.Context()

		ctx, stop := srv.requestContext(reqCtx)
		defer stop()

		assertContextNotDone(t, ctx)

		// server shutdown must propagate to the derived context via AfterFunc
		srv.ctxCancel()

		assertContextDone(t, ctx, context.Canceled)
		// the request context is a parent, so it must be untouched
		assertContextNotDone(t, reqCtx)
	})

	t.Run("RequestContextCancels", func(t *testing.T) {
		srv := newTestServer(t, true)
		reqCtx, reqCancel := context.WithCancel(context.Background())

		ctx, stop := srv.requestContext(reqCtx)
		defer stop()

		assertContextNotDone(t, ctx)

		// cancelling the transport's request context must done the derived one
		reqCancel()

		assertContextDone(t, ctx, context.Canceled)
		// the server context is a parent, so it must be untouched
		assertContextNotDone(t, srv.ctx)
	})

	t.Run("StopCancels", func(t *testing.T) {
		srv := newTestServer(t, true)
		reqCtx := t.Context()

		ctx, stop := srv.requestContext(reqCtx)

		assertContextNotDone(t, ctx)

		// the returned stop func must done the derived context without
		// touching either parent
		stop()

		assertContextDone(t, ctx, context.Canceled)
		assertContextNotDone(t, reqCtx)
		assertContextNotDone(t, srv.ctx)
	})

	t.Run("NilRequestContextStillCancelsOnShutdown", func(t *testing.T) {
		srv := newTestServer(t, true)

		// a nil request context falls back to Background but must still be
		// cancelled by server shutdown
		nilContext := (context.Context)(nil)
		ctx, stop := srv.requestContext(nilContext)
		defer stop()

		assertContextNotDone(t, ctx)

		srv.ctxCancel()

		assertContextDone(t, ctx, context.Canceled)
	})
}

func TestServer_RealInvokeGate(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		// just make a basic call with valid everything
		ctx, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsError() {
			t.Errorf("expected no error from realInvokeGate, got %v", res)
		}
		// on success the gate must hand back a populated HandlerContext
		if ctx.Token == nil {
			t.Error("expected populated HandlerContext on success, got empty token")
		}
	})

	t.Run("SuccessWrite", func(t *testing.T) {
		srv := newTestServer(t, true)
		// validTestJWT carries st2138:op:w, so it satisfies write access
		transportContext := validTestTransportContext(nil)

		ctx, res := srv.realInvokeGate(transportContext, EndpointSetValue, true)
		if res.IsError() {
			t.Errorf("expected no error from realInvokeGate with write scope, got %v", res)
		}
		if ctx.Token == nil {
			t.Error("expected populated HandlerContext on success, got empty token")
		}
	})

	t.Run("InvalidTransportContext", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		// simulate an invalid transport context
		transportContext.AccessToken = "invalid"

		_, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsOk() {
			t.Errorf("expected error from realInvokeGate with invalid transport context, got %v", res)
		}
	})

	t.Run("NoReadScope", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		transportContext.AccessToken = makeTestJwtToken(t, []string{}) // no scopes

		_, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsOk() {
			t.Errorf("expected error from realInvokeGate with no read scope, got %v", res)
		}
	})

	t.Run("NoWriteScope", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		// read scope only (st2138:op without :w), so write access must be denied
		transportContext.AccessToken = makeTestJwtToken(t, []string{st2138.ScopeOp})

		_, res := srv.realInvokeGate(transportContext, EndpointSetValue, true)
		if res.IsOk() {
			t.Errorf("expected error from realInvokeGate with no write scope, got %v", res)
		}
	})

	t.Run("DeniedFromAccessAllowed", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		handlerCalled := 0
		var observed context.Context
		srv.RegisterAccessHandler(func(endpoint EndpointType, ctx HandlerContext) bool {
			if endpoint != EndpointGetDevice {
				t.Errorf("expected endpoint %v, got %v", EndpointGetDevice, endpoint)
			}
			if ctx.Token == nil {
				t.Errorf("expected parsed token from access token")
			}
			observed = ctx.Context()
			// make sure the ctx is not done yet when the access handler is called
			assertContextNotDone(t, observed)
			handlerCalled++
			return false // deny access
		})

		_, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsOk() {
			t.Errorf("expected error from realInvokeGate with access denied, got %v", res)
		}
		if handlerCalled != 1 {
			t.Errorf("expected access handler to be called once, got %d", handlerCalled)
		}
		// the gate owns cleanup on the denial path: the context it built must be
		// released before returning, so no caller is left holding it. This also
		// covers the scope-denial branch, which shares the same release call.
		if observed == nil {
			t.Fatal("expected access handler to observe a non-nil request context")
		}
		assertContextDone(t, observed, context.Canceled)
	})

	t.Run("AccessHandlerObservesRequestContext", func(t *testing.T) {
		srv := newTestServer(t, true)
		transportContext := validTestTransportContext(nil)

		// the gate must build the request context BEFORE running the access
		// handler, so a handler that inspects ctx.Context() sees a live context.
		var observed context.Context
		srv.RegisterAccessHandler(func(endpoint EndpointType, ctx HandlerContext) bool {
			observed = ctx.Context()
			return true
		})

		handlerContext, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsError() {
			t.Fatalf("expected OK from realInvokeGate, got %v", res)
		}
		defer handlerContext.release()

		if observed == nil {
			t.Fatal("expected access handler to observe a non-nil request context")
		}
		assertContextNotDone(t, observed)
		// the gate hands that same live context back to the caller
		if handlerContext.Context() != observed {
			t.Error("expected the gate to return the context the access handler saw")
		}
		// release must cancel it
		handlerContext.release()
		assertContextDone(t, observed, context.Canceled)
	})

	t.Run("AuthzDisabled", func(t *testing.T) {
		srv := newTestServer(t, false) // authz disabled
		transportContext := validTestTransportContext(nil)

		// with authz disabled, any token should be accepted
		transportContext.AccessToken = "invalid"

		srv.accessHandler = func(endpoint EndpointType, ctx HandlerContext) bool {
			t.Error("expected access handler to not be called when authz is disabled")
			return false
		}

		_, res := srv.realInvokeGate(transportContext, EndpointGetDevice, false)
		if res.IsError() {
			t.Errorf("expected no error from realInvokeGate with authz disabled, got %v", res)
		}
	})
}

// mockInvokeGateFn replaces srv.invokeGateFn with a stub that asserts the wrapper
// passed the expected endpoint and writeAccess, then returns the given ctx and
// res. Pass an OK res for the normal path or an error res to exercise a gate
// failure.
func mockInvokeGateFn(t *testing.T, srv *server, expectedEndpoint EndpointType,
	expectedWrite bool, ctx HandlerContext, res StatusResult,
) {
	srv.invokeGateFn = func(_ TransportContext, endpoint EndpointType, writeAccess bool) (HandlerContext, StatusResult) {
		if endpoint != expectedEndpoint {
			t.Errorf("expected gate endpoint %v, got %v", expectedEndpoint, endpoint)
		}
		if writeAccess != expectedWrite {
			t.Errorf("expected gate writeAccess %v, got %v", expectedWrite, writeAccess)
		}
		return ctx, res
	}
}

func TestServer_InvokeHandler(t *testing.T) {
	// just an empty token ref, so we can compare by reference later
	testToken := &jwt.Token{}
	handlerContext := HandlerContext{
		Token: testToken,
	}

	// basic run through of the invokeHandler helper function
	t.Run("FindsHandler", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, handlerContext, StatusWithCode(StatusCodeOk, ""))
		transportContext := validTestTransportContext(nil)

		handlerCalled := 0
		_, res := invokeHandler(srv, transportContext, EndpointGetDevice, false,
			map[uint16]func(){
				11: func() {
					// since we can't == funcs, make a func we can test
					handlerCalled++
				},
			}, 11, "", func(call func(), ctx HandlerContext) (struct{}, StatusResult) {
				// call the call func to test if its the right one
				call()
				if ctx.Token != testToken {
					t.Errorf("expected handler context to be passed through, got %v", ctx.Token)
				}
				return struct{}{}, StatusResult{Code: StatusCodeOk}
			},
		)
		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if res.IsError() {
			t.Errorf("expected no error from invokeHandler, got %v", res)
		}
	})

	t.Run("GateError", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{},
			StatusResult{Code: StatusCodeInvalidArgument, Error: "TEST_ERROR"})
		transportContext := validTestTransportContext(nil)
		_, res := invokeHandler(srv, transportContext, EndpointGetDevice, false, map[uint16]func(){},
			11, "", func(call func(), ctx HandlerContext) (struct{}, StatusResult) {
				t.Error("expected gate error to short-circuit handler invocation, but handler was called")
				return struct{}{}, StatusResult{Code: StatusCodeOk}
			})
		if res.IsOk() {
			t.Error("expected error from invokeHandler due to gate error, got OK")
		}
		if res.Error != "TEST_ERROR" {
			t.Errorf("expected error message 'TEST_ERROR', got %q", res.Error)
		}
	})

	t.Run("HandlerNotFound", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, handlerContext, StatusWithCode(StatusCodeOk, ""))
		transportContext := validTestTransportContext(nil)
		_, res := invokeHandler(srv, transportContext, EndpointGetDevice, false, map[uint16]func(){},
			11, "", func(call func(), ctx HandlerContext) (struct{}, StatusResult) {
				t.Error("expected handler not found to short-circuit handler invocation, but handler was called")
				return struct{}{}, StatusResult{Code: StatusCodeOk}
			})
		if res.IsOk() {
			t.Error("expected error from invokeHandler due to handler not found, got OK")
		}
		if res.Code != StatusCodeNotFound {
			t.Errorf("expected error code %v for handler not found, got %v", StatusCodeNotFound, res.Code)
		}
	})
}

func TestServer_InvokeGetDeviceHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		expected := st2138.Device{Proto: &protos.Device{Slot: 11}}
		handlerCalled := 0
		srv.getDeviceHandlers[11] = func(ctx HandlerContext, req GetDeviceRequest, stream DeviceStream) StatusResult {
			handlerCalled++
			if req.Slot != 11 {
				t.Errorf("expected slot 11, got %d", req.Slot)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			if err := stream.SendDevice(expected); err != nil {
				t.Errorf("unexpected SendDevice error: %v", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.DeviceComponent]{}
		status := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), GetDeviceRequest{Slot: 11}, stream)

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 streamed device component, got %d", len(stream.Items))
		}
		if stream.Items[0].Proto.GetDevice() != expected.Proto {
			t.Errorf("expected device %v, got %v", expected.Proto, stream.Items[0])
		}
	})

	t.Run("OkWithoutSendDeviceIsInternal", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getDeviceHandlers[11] = func(ctx HandlerContext, req GetDeviceRequest, stream DeviceStream) StatusResult {
			if err := stream.Send(st2138.ParamComponent{Oid: "a"}); !errors.Is(err, ErrDeviceNotSent) {
				t.Errorf("Send before SendDevice error = %v, want ErrDeviceNotSent", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.DeviceComponent]{}
		status := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), GetDeviceRequest{Slot: 11}, stream)
		if status.Code != StatusCodeInternal {
			t.Errorf("expected internal status, got %v", status)
		}
		if len(stream.Items) != 0 {
			t.Errorf("expected no chunks delivered, got %d", len(stream.Items))
		}
	})

	// An unsent device with an OK status produces a specific Internal status error. An erroring
	// (non-OK) response should not go down this branch, returning it's error as is.
	t.Run("ErrorWithoutSendDeviceIsPassedThrough", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getDeviceHandlers[11] = func(ctx HandlerContext, req GetDeviceRequest, stream DeviceStream) StatusResult {
			return StatusWithCode(StatusCodeNotFound, "no device")
		}

		status := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), GetDeviceRequest{Slot: 11}, &sliceStream[st2138.DeviceComponent]{})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected not found status from handler, got %v", status)
		}
	})

	t.Run("SendFailsAfterShutdown", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		srv.getDeviceHandlers[11] = func(ctx HandlerContext, req GetDeviceRequest, stream DeviceStream) StatusResult {
			// Simulate the server shutting down mid-stream; the shutdownStream
			// wrapper must surface it as a Send error.
			srv.ctxCancel()
			if err := stream.SendDevice(st2138.Device{Proto: &protos.Device{Slot: 11}}); !errors.Is(err, context.Canceled) {
				t.Errorf("expected SendDevice to fail with context.Canceled after shutdown, got %v", err)
			}
			return StatusWithCode(StatusCodeInternal, "send failed")
		}

		stream := &sliceStream[st2138.DeviceComponent]{}
		status := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), GetDeviceRequest{Slot: 11}, stream)
		if status.Code != StatusCodeInternal {
			t.Errorf("expected internal status from handler, got %v", status)
		}
		if len(stream.Items) != 0 {
			t.Errorf("expected no chunks delivered after shutdown, got %d", len(stream.Items))
		}
	})

	// The server passes through the fields of the GetDeviceRequest to the handler.
	t.Run("PassesFieldsThrough", func(t *testing.T) {
		tests := []struct {
			name string
			req  GetDeviceRequest
		}{
			{"AllSet", GetDeviceRequest{Slot: 11, Language: "es", DetailLevel: st2138.DetailLevelMinimal, SubscribedOids: []string{"a", "b"}}},
			{"UnknownButWellFormedLanguage", GetDeviceRequest{Slot: 11, Language: "xx"}},          // Pass language code along so long as format is correct
			{"UnsetPassedAsIs", GetDeviceRequest{Slot: 11, DetailLevel: st2138.DetailLevelUnset}}, // Unset detail level should be unmutated
			{"Defaults", GetDeviceRequest{Slot: 11}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				srv := newTestServer(t, true)
				mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

				var got GetDeviceRequest
				called := false
				srv.getDeviceHandlers[11] = func(_ HandlerContext, req GetDeviceRequest, ds DeviceStream) StatusResult {
					device, err := st2138.NewDevice(req.Slot).Build()
					if err != nil {
						t.Fatalf("expected no error for builder with valid value, got %v", err)
					}
					if err := ds.SendDevice(device); err != nil {
						t.Fatalf("expected no error for SendDevice, got %v", err)
					}
					called = true
					got = req
					return StatusWithCode(StatusCodeOk, "")
				}

				res := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), tt.req, &sliceStream[st2138.DeviceComponent]{})
				if res.IsError() {
					t.Fatalf("unexpected error: %v", res)
				}
				if !called {
					t.Fatal("expected handler to be called")
				}
				// Check that the handler received the same fields as the request.
				if got.Slot != tt.req.Slot || got.Language != tt.req.Language || got.DetailLevel != tt.req.DetailLevel {
					t.Errorf("handler got %+v, want %+v", got, tt.req)
				}
				if !slices.Equal(got.SubscribedOids, tt.req.SubscribedOids) {
					t.Errorf("handler got SubscribedOids %v, want %v", got.SubscribedOids, tt.req.SubscribedOids)
				}
			})
		}
	})

	// Invalid device request fields error before reaching the handler.
	t.Run("RejectsInvalidArguments", func(t *testing.T) {
		tests := []struct {
			name string
			req  GetDeviceRequest
		}{
			{"DetailLevelTooLarge", GetDeviceRequest{Slot: 11, DetailLevel: 99}},
			{"DetailLevelNegative", GetDeviceRequest{Slot: 11, DetailLevel: -1}},
			{"LanguageWord", GetDeviceRequest{Slot: 11, Language: "english"}},
			{"LanguageUppercase", GetDeviceRequest{Slot: 11, Language: "EN"}},
			{"LanguageBadRegion", GetDeviceRequest{Slot: 11, Language: "en-us"}},
			{"SubscribedOidsInvalid", GetDeviceRequest{Slot: 11, SubscribedOids: []string{"gain", "stream"}}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				srv := newTestServer(t, true)
				mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))
				srv.getDeviceHandlers[11] = func(HandlerContext, GetDeviceRequest, DeviceStream) StatusResult {
					t.Error("handler must not be called for an invalid request")
					return StatusWithCode(StatusCodeOk, "")
				}

				res := srv.InvokeGetDeviceHandler(validTestTransportContext(nil), tt.req, &sliceStream[st2138.DeviceComponent]{})
				if res.Code != StatusCodeInvalidArgument {
					t.Errorf("expected InvalidArgument, got %v", res)
				}
			})
		}
	})

	// The server only validates the request fields after authorization checks have passed.
	t.Run("AuthorizationCheckedBeforeValidation", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetDevice, false, HandlerContext{}, StatusWithCode(StatusCodePermissionDenied, "denied"))
		srv.getDeviceHandlers[11] = func(HandlerContext, GetDeviceRequest, DeviceStream) StatusResult {
			t.Error("handler must not be called when authorization fails")
			return StatusWithCode(StatusCodeOk, "")
		}

		res := srv.InvokeGetDeviceHandler(validTestTransportContext(nil),
			GetDeviceRequest{Slot: 11, DetailLevel: 99, Language: "english"}, &sliceStream[st2138.DeviceComponent]{})
		if res.Code != StatusCodePermissionDenied {
			t.Errorf("expected the authorization error to win over validation, got %v", res)
		}
	})
}

func TestServer_InvokeGetValueHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetValue, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		expected := st2138.Value{}
		handlerCalled := 0
		srv.getValueHandlers[7] = func(ctx HandlerContext, req GetValueRequest) (st2138.Value, StatusResult) {
			handlerCalled++
			if req.Slot != 7 {
				t.Errorf("expected slot 7, got %d", req.Slot)
			}
			if req.Fqoid != "test/param" {
				t.Errorf("expected fqoid 'test/param', got %s", req.Fqoid)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return Reply(expected)
		}

		actual, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if !proto.Equal(actual.Proto, expected.Proto) {
			t.Errorf("expected value %v, got %v", expected, actual)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		_, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "/invalid/fqoid"})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
	})

	// With no GetValue handler registered, the value is derived from the
	// registered GetComponent handler (kind PARAM) by projecting out the param's
	// value. The gate is still evaluated as a GetValue request.
	t.Run("DerivesFromGetComponentWhenUnregistered", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetValue, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		paramCalled := 0
		srv.getComponentHandlers[7] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			paramCalled++
			if req.Slot != 7 || req.Fqoid != "test/param" || req.Kind != st2138.ComponentKindParam {
				t.Errorf("unexpected args slot=%d fqoid=%q kind=%v", req.Slot, req.Fqoid, req.Kind)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the GetComponent handler")
			}
			p, err := st2138.NewParamInt32(42).Build()
			if err != nil {
				t.Fatalf("expected no error for builder with valid value, got %v", err)
			}
			return &st2138.ParamComponent{Oid: req.Fqoid, Param: p}, StatusWithCode(StatusCodeOk, "")
		}

		actual, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})

		if _, ok := srv.getValueHandlers[7]; ok {
			t.Error("expected no GetValue handler registered for slot 7")
		}
		if paramCalled != 1 {
			t.Errorf("expected GetComponent handler to be called once, got %d", paramCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		p, err := st2138.NewParamInt32(42).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		if !proto.Equal(actual.Proto, p.Proto.GetValue()) {
			t.Errorf("expected derived value 42, got %v", actual)
		}
	})

	// A registered GetValue handler takes precedence: the GetComponent handler must
	// not be consulted even when both are present.
	t.Run("PrefersRegisteredGetValueOverGetComponent", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getValueHandlers[7] = func(ctx HandlerContext, req GetValueRequest) (st2138.Value, StatusResult) {
			p, err := st2138.NewParamInt32(1).Build()
			if err != nil {
				t.Fatalf("expected no error for builder with valid value, got %v", err)
			}
			return Reply(st2138.Value{Proto: p.Proto.GetValue()})
		}
		srv.getComponentHandlers[7] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			t.Error("GetComponent handler must not be called when a GetValue handler is registered")
			return nil, StatusWithCode(StatusCodeInternal, "should not happen")
		}

		actual, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		p, err := st2138.NewParamInt32(1).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		if !proto.Equal(actual.Proto, p.Proto.GetValue()) {
			t.Errorf("expected value 1 from GetValue handler, got %v", actual)
		}
	})

	// An error from the GetComponent handler propagates unchanged through the derive
	// path.
	t.Run("PropagatesGetComponentErrorWhenDeriving", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[7] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			return nil, StatusWithCode(StatusCodeNotFound, "param not found: test/param")
		}

		_, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound propagated from GetComponent, got %v", status.Code)
		}
	})

	// A GetComponent handler that reports Ok but returns no param violates the
	// handler contract; the derive path surfaces it as Internal rather than
	// returning an empty value with an Ok status.
	t.Run("InternalWhenDerivedParamProtoIsNil", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[7] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			return nil, StatusWithCode(StatusCodeOk, "")
		}

		_, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal for nil derived param, got %v", status.Code)
		}
	})

	// GetValue rejects a non-ParamComponent response as an Internal error.
	t.Run("InternalWhenDerivedComponentIsNotParam", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[7] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			return Reply(st2138.CommandComponent{Oid: req.Fqoid, Command: st2138.Param{Proto: &protos.Param{}}})
		}

		_, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal for non-param derived component, got %v", status.Code)
		}
	})

	// With neither a GetValue nor a GetComponent handler registered, the request is a
	// NotFound as before.
	t.Run("NotFoundWhenNeitherRegistered", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetValue, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		_, status := srv.InvokeGetValueHandler(validTestTransportContext(nil), GetValueRequest{Slot: 7, Fqoid: "test/param"})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})
}

func TestServer_InvokeSetValueHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointSetValue, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := 0
		var got []SetValueEntry
		srv.setValueHandlers[3] = func(ctx HandlerContext, req SetValueRequest) StatusResult {
			handlerCalled++
			got = req.Entries
			if req.Slot != 3 {
				t.Errorf("expected slot 3, got %d", req.Slot)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeSetValueHandler(validTestTransportContext(nil), SetValueRequest{Slot: 3, Entries: []SetValueEntry{{Fqoid: "test/param", Value: int32(42)}}})

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if len(got) != 1 || got[0].Value != int32(42) {
			t.Errorf("expected the entry batch to reach the handler unchanged, got %v", got)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointSetValue, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		// Validation runs inside the handler callback, after lookup, so a handler
		// must be registered for the invalid fqoid to be rejected.
		handlerCalled := false
		srv.setValueHandlers[0] = func(ctx HandlerContext, req SetValueRequest) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeSetValueHandler(validTestTransportContext(nil), SetValueRequest{Slot: 0, Entries: []SetValueEntry{{Fqoid: "/invalid/fqoid", Value: int32(1)}}})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	t.Run("MultipleEntries", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointSetValue, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		callCount := 0
		var got []SetValueEntry
		srv.setValueHandlers[0] = func(ctx HandlerContext, req SetValueRequest) StatusResult {
			callCount++
			got = req.Entries
			return StatusWithCode(StatusCodeOk, "")
		}

		entries := []SetValueEntry{
			{Fqoid: "a", Value: int32(1)},
			{Fqoid: "b", Value: int32(2)},
		}
		status := srv.InvokeSetValueHandler(validTestTransportContext(nil), SetValueRequest{Slot: 0, Entries: entries})

		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if callCount != 1 {
			t.Errorf("expected handler called once with the full batch, got %d", callCount)
		}
		if len(got) != 2 {
			t.Errorf("expected 2 entries delivered to handler, got %d", len(got))
		}
	})

	t.Run("HandlerError", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointSetValue, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.setValueHandlers[0] = func(ctx HandlerContext, req SetValueRequest) StatusResult {
			return StatusWithCode(StatusCodeInvalidArgument, "bad value")
		}

		status := srv.InvokeSetValueHandler(validTestTransportContext(nil), SetValueRequest{Slot: 0, Entries: []SetValueEntry{{Fqoid: "a", Value: int32(1)}}})
		if status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument status, got %v", status.Code)
		}
	})
}

func TestServer_InvokeGetComponentHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		param, err := st2138.NewParamInt32(7).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		expected := st2138.ParamComponent{Oid: "test/param", Param: param}
		handlerCalled := 0
		srv.getComponentHandlers[22] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			handlerCalled++
			if req.Slot != 22 {
				t.Errorf("expected slot 22, got %d", req.Slot)
			}
			if req.Fqoid != "test/param" || req.Kind != st2138.ComponentKindParam {
				t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return Reply(expected)
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if !proto.Equal(actual.Proto, st2138.ComponentResponseOf(expected).Proto) {
			t.Errorf("expected value %v, got %v", expected, actual)
		}
	})

	t.Run("SuccessWithLanguagePack", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		expected := st2138.LanguagePackComponent{Language: "en", Pack: &protos.LanguagePack{Name: "catena", Words: map[string]string{"word": "hello"}}}
		handlerCalled := 0
		srv.getComponentHandlers[22] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			handlerCalled++
			if req.Slot != 22 {
				t.Errorf("expected slot 22, got %d", req.Slot)
			}
			if req.Fqoid != "en" || req.Kind != st2138.ComponentKindLanguagePack {
				t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return Reply(expected)
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "en", Kind: st2138.ComponentKindLanguagePack})

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if !proto.Equal(actual.Proto, st2138.ComponentResponseOf(expected).Proto) {
			t.Errorf("expected value %v, got %v", expected, actual)
		}
	})

	// An OK response should always return a component.
	t.Run("InternalWhenOkWithNilComponent", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
			return nil, StatusWithCode(StatusCodeOk, "")
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal, got %v", status.Code)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})

	// A nil internal proto is an error.
	t.Run("InternalWhenComponentProtoIsNil", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
			return Reply(st2138.ParamComponent{Param: st2138.Param{Proto: nil}})
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal, got %v", status.Code)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})

	// typed-nil pointers should be treated as nil components and return empty ComponentResponse chunks.
	t.Run("InternalWhenComponentPointerIsTypedNil", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
			return (*st2138.ParamComponent)(nil), StatusWithCode(StatusCodeOk, "")
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal, got %v", status.Code)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})

	// The returned component must match the requested kind.
	t.Run("InternalWhenKindMismatches", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
			return Reply(st2138.MenuComponent{Oid: "status/main", Menu: st2138.Menu{Proto: &protos.Menu{}}})
		}

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
		if status.Code != StatusCodeInternal {
			t.Errorf("expected Internal, got %v", status.Code)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})

	// Handler errors take precedence over the kind mismatch or nil components.
	t.Run("HandlerErrorIsPassedThrough", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
			return st2138.MenuComponent{Oid: "status/main", Menu: st2138.Menu{Proto: &protos.Menu{}}}, StatusWithCode(StatusCodeNotFound, "component not found")
		}

		_, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})

	t.Run("RejectsInvalidKind", func(t *testing.T) {
		for _, kind := range []st2138.ComponentKind{st2138.ComponentKindUnused, st2138.ComponentKind(99)} {
			srv := newTestServer(t, true)
			mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

			handlerCalled := 0
			srv.getComponentHandlers[22] = func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
				handlerCalled++
				return nil, StatusWithCode(StatusCodeOk, "")
			}

			actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: kind})
			if handlerCalled != 0 {
				t.Errorf("kind %v: handler must not run", kind)
			}
			if status.Code != StatusCodeInvalidArgument {
				t.Errorf("kind %v: expected InvalidArgument, got %v", kind, status.Code)
			}
			if actual.Proto != nil {
				t.Errorf("kind %v: expected empty response, got %v", kind, actual)
			}
		}
	})

	t.Run("NotFoundWhenUnregistered", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		_, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "missing", Kind: st2138.ComponentKindMenu})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "/invalid/fqoid", Kind: st2138.ComponentKindParam})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})

	t.Run("InvalidLanguageCode", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointGetComponent, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		actual, status := srv.InvokeGetComponentHandler(validTestTransportContext(nil), GetComponentRequest{Slot: 22, Fqoid: "test/param", Kind: st2138.ComponentKindLanguagePack})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid language code: test/param" {
			t.Errorf("expected error message 'invalid language code: test/param', got %q", status.Error)
		}
		if actual.Proto != nil {
			t.Errorf("expected empty response, got %v", actual)
		}
	})
}

func TestServer_InvokeReadAssetHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointReadAsset, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		dp := st2138.DataPayload{
			Metadata: map[string]string{"content-type": "image/png"},
			Payload:  []byte("fake image"),
		}
		expected, _ := st2138.ToAsset(dp, false)

		handlerCalled := 0
		srv.readAssetHandlers[5] = func(ctx HandlerContext, req ReadAssetRequest, stream Stream[st2138.Asset]) StatusResult {
			handlerCalled++
			if req.Slot != 5 {
				t.Errorf("expected slot 5, got %d", req.Slot)
			}
			if req.Fqoid != "test/asset" {
				t.Errorf("expected fqoid 'test/asset', got %s", req.Fqoid)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			if err := stream.Send(expected); err != nil {
				t.Errorf("unexpected Send error: %v", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.Asset]{}
		status := srv.InvokeReadAssetHandler(validTestTransportContext(nil), ReadAssetRequest{Slot: 5, Fqoid: "test/asset"}, stream)

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 streamed asset chunk, got %d", len(stream.Items))
		}
		if !proto.Equal(stream.Items[0].Proto, expected.Proto) {
			t.Errorf("expected asset %v, got %v", expected, stream.Items[0])
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointReadAsset, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := false
		srv.readAssetHandlers[5] = func(ctx HandlerContext, req ReadAssetRequest, stream Stream[st2138.Asset]) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeReadAssetHandler(validTestTransportContext(nil), ReadAssetRequest{Slot: 5, Fqoid: "/invalid/fqoid"}, &sliceStream[st2138.Asset]{})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	t.Run("SendFailsAfterShutdown", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointReadAsset, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		srv.readAssetHandlers[5] = func(ctx HandlerContext, req ReadAssetRequest, stream Stream[st2138.Asset]) StatusResult {
			// Simulate the server shutting down mid-stream; the shutdownStream
			// wrapper must surface it as a Send error.
			srv.ctxCancel()
			if err := stream.Send(st2138.Asset{}); err == nil {
				t.Error("expected Send to fail after shutdown began")
			}
			return StatusWithCode(StatusCodeInternal, "send failed")
		}

		stream := &sliceStream[st2138.Asset]{}
		status := srv.InvokeReadAssetHandler(validTestTransportContext(nil), ReadAssetRequest{Slot: 5, Fqoid: "test/asset"}, stream)
		if status.Code != StatusCodeInternal {
			t.Errorf("expected internal status from handler, got %v", status)
		}
		if len(stream.Items) != 0 {
			t.Errorf("expected no chunks delivered after shutdown, got %d", len(stream.Items))
		}
	})
}

func TestServer_InvokeCreateAssetHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointCreateAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		dp := st2138.DataPayload{Payload: []byte("fake image")}
		asset, _ := st2138.ToAsset(dp, true)

		handlerCalled := 0
		srv.createAssetHandlers[5] = func(ctx HandlerContext, req CreateAssetRequest) StatusResult {
			handlerCalled++
			if req.Slot != 5 {
				t.Errorf("expected slot 5, got %d", req.Slot)
			}
			if req.Fqoid != "test/asset" {
				t.Errorf("expected fqoid 'test/asset', got %s", req.Fqoid)
			}
			if !proto.Equal(req.Asset.Proto, asset.Proto) {
				t.Errorf("expected asset to be passed through unchanged")
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeCreateAssetHandler(validTestTransportContext(nil), CreateAssetRequest{Slot: 5, Fqoid: "test/asset", Asset: asset})
		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointCreateAsset, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := false
		srv.createAssetHandlers[5] = func(ctx HandlerContext, req CreateAssetRequest) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeCreateAssetHandler(validTestTransportContext(nil), CreateAssetRequest{Slot: 5, Fqoid: "/invalid/fqoid", Asset: st2138.Asset{}})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	t.Run("NoHandler", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointCreateAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		status := srv.InvokeCreateAssetHandler(validTestTransportContext(nil), CreateAssetRequest{Slot: 7, Fqoid: "missing", Asset: st2138.Asset{}})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound when no handler registered, got %v", status)
		}
	})
}

func TestServer_InvokeUpdateAssetHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointUpdateAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		dp := st2138.DataPayload{Payload: []byte("fake image")}
		asset, _ := st2138.ToAsset(dp, true)

		handlerCalled := 0
		srv.updateAssetHandlers[5] = func(ctx HandlerContext, req UpdateAssetRequest) StatusResult {
			handlerCalled++
			if req.Slot != 5 {
				t.Errorf("expected slot 5, got %d", req.Slot)
			}
			if req.Fqoid != "test/asset" {
				t.Errorf("expected fqoid 'test/asset', got %s", req.Fqoid)
			}
			if !proto.Equal(req.Asset.Proto, asset.Proto) {
				t.Errorf("expected asset to be passed through unchanged")
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeUpdateAssetHandler(validTestTransportContext(nil), UpdateAssetRequest{Slot: 5, Fqoid: "test/asset", Asset: asset})
		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointUpdateAsset, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := false
		srv.updateAssetHandlers[5] = func(ctx HandlerContext, req UpdateAssetRequest) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeUpdateAssetHandler(validTestTransportContext(nil), UpdateAssetRequest{Slot: 5, Fqoid: "/invalid/fqoid", Asset: st2138.Asset{}})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	t.Run("NoHandler", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointUpdateAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		status := srv.InvokeUpdateAssetHandler(validTestTransportContext(nil), UpdateAssetRequest{Slot: 7, Fqoid: "missing", Asset: st2138.Asset{}})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound when no handler registered, got %v", status)
		}
	})
}

func TestServer_InvokeDeleteAssetHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointDeleteAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := 0
		srv.deleteAssetHandlers[5] = func(ctx HandlerContext, req DeleteAssetRequest) StatusResult {
			handlerCalled++
			if req.Slot != 5 {
				t.Errorf("expected slot 5, got %d", req.Slot)
			}
			if req.Fqoid != "test/asset" {
				t.Errorf("expected fqoid 'test/asset', got %s", req.Fqoid)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeDeleteAssetHandler(validTestTransportContext(nil), DeleteAssetRequest{Slot: 5, Fqoid: "test/asset"})
		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointDeleteAsset, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := false
		srv.deleteAssetHandlers[5] = func(ctx HandlerContext, req DeleteAssetRequest) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeDeleteAssetHandler(validTestTransportContext(nil), DeleteAssetRequest{Slot: 5, Fqoid: "/invalid/fqoid"})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	t.Run("NoHandler", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointDeleteAsset, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		status := srv.InvokeDeleteAssetHandler(validTestTransportContext(nil), DeleteAssetRequest{Slot: 7, Fqoid: "missing"})
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound when no handler registered, got %v", status)
		}
	})
}

// TestServer_AssetWriteRequiresNonMonitorScope proves the asset write endpoints
// enforce the ST 2138 scope rule: adm, op, or cfg write is accepted, but a
// caller holding only the monitor write scope is rejected with PermissionDenied
// and the business handler never runs.
func TestServer_AssetWriteRequiresNonMonitorScope(t *testing.T) {
	sampleAsset, _ := st2138.ToAsset(st2138.DataPayload{Payload: []byte("data")}, true)

	endpoints := []struct {
		name     string
		endpoint EndpointType
		register func(srv *server, called *bool)
		invoke   func(srv *server, tc TransportContext) StatusResult
	}{
		{
			name:     "CreateAsset",
			endpoint: EndpointCreateAsset,
			register: func(srv *server, called *bool) {
				srv.createAssetHandlers[0] = func(HandlerContext, CreateAssetRequest) StatusResult {
					*called = true
					return StatusWithCode(StatusCodeOk, "")
				}
			},
			invoke: func(srv *server, tc TransportContext) StatusResult {
				return srv.InvokeCreateAssetHandler(tc, CreateAssetRequest{Slot: 0, Fqoid: "asset", Asset: sampleAsset})
			},
		},
		{
			name:     "UpdateAsset",
			endpoint: EndpointUpdateAsset,
			register: func(srv *server, called *bool) {
				srv.updateAssetHandlers[0] = func(HandlerContext, UpdateAssetRequest) StatusResult {
					*called = true
					return StatusWithCode(StatusCodeOk, "")
				}
			},
			invoke: func(srv *server, tc TransportContext) StatusResult {
				return srv.InvokeUpdateAssetHandler(tc, UpdateAssetRequest{Slot: 0, Fqoid: "asset", Asset: sampleAsset})
			},
		},
		{
			name:     "DeleteAsset",
			endpoint: EndpointDeleteAsset,
			register: func(srv *server, called *bool) {
				srv.deleteAssetHandlers[0] = func(HandlerContext, DeleteAssetRequest) StatusResult {
					*called = true
					return StatusWithCode(StatusCodeOk, "")
				}
			},
			invoke: func(srv *server, tc TransportContext) StatusResult {
				return srv.InvokeDeleteAssetHandler(tc, DeleteAssetRequest{Slot: 0, Fqoid: "asset"})
			},
		},
	}

	scopes := []struct {
		name   string
		ctx    HandlerContext
		wantOK bool
	}{
		{"MonitorRejected", HandlerContext{writeScopes: map[string]struct{}{st2138.ScopeMon: {}}, authzEnabled: true}, false},
		{"NoWriteScopeRejected", HandlerContext{writeScopes: map[string]struct{}{}, authzEnabled: true}, false},
		{"OpAccepted", HandlerContext{writeScopes: map[string]struct{}{st2138.ScopeOp: {}}, authzEnabled: true}, true},
		{"CfgAccepted", HandlerContext{writeScopes: map[string]struct{}{st2138.ScopeCfg: {}}, authzEnabled: true}, true},
		{"AdmAccepted", HandlerContext{writeScopes: map[string]struct{}{st2138.ScopeAdm: {}}, authzEnabled: true}, true},
	}

	for _, ep := range endpoints {
		for _, sc := range scopes {
			t.Run(ep.name+"/"+sc.name, func(t *testing.T) {
				srv := newTestServer(t, true)
				called := false
				ep.register(srv, &called)
				// The gate is mocked to admit the request with the given ctx so the
				// endpoint-specific scope check is what is under test here.
				mockInvokeGateFn(t, srv, ep.endpoint, true, sc.ctx, StatusWithCode(StatusCodeOk, ""))

				status := ep.invoke(srv, validTestTransportContext(nil))

				if sc.wantOK {
					if status.IsError() {
						t.Errorf("expected OK, got %v", status)
					}
					if !called {
						t.Error("expected handler to be called for accepted scope")
					}
				} else {
					if status.Code != StatusCodePermissionDenied {
						t.Errorf("expected PermissionDenied, got %v", status)
					}
					if called {
						t.Error("handler must not run when the scope is rejected")
					}
				}
			})
		}
	}
}

func TestServer_InvokeExecuteCommandHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointExecuteCommand, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		payload := "test-payload"
		commandResult := st2138.CommandNoResponse()
		handlerCalled := 0
		srv.executeCommandHandlers[9] = func(ctx HandlerContext, req ExecuteCommandRequest, stream Stream[st2138.CommandResponse]) StatusResult {
			handlerCalled++
			if req.Slot != 9 {
				t.Errorf("expected slot 9, got %d", req.Slot)
			}
			if req.CommandFqoid != "test/command" {
				t.Errorf("expected commandFqoid 'test/command', got %s", req.CommandFqoid)
			}
			if req.Payload != payload {
				t.Errorf("expected payload %v, got %v", payload, req.Payload)
			}
			if req.Respond != true {
				t.Errorf("expected gotRespond to be true, got %v", req.Respond)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			stream.Send(commandResult)
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.CommandResponse]{}
		status := srv.InvokeExecuteCommandHandler(validTestTransportContext(nil), ExecuteCommandRequest{Slot: 9, CommandFqoid: "test/command", Payload: payload, Respond: true}, stream)

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 streamed command result, got %d", len(stream.Items))
		}
		if stream.Items[0] != commandResult {
			t.Error("expected streamed command result to match the one returned by the handler")
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointExecuteCommand, true, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := false
		srv.executeCommandHandlers[9] = func(ctx HandlerContext, req ExecuteCommandRequest, stream Stream[st2138.CommandResponse]) StatusResult {
			handlerCalled = true
			return StatusWithCode(StatusCodeOk, "")
		}

		status := srv.InvokeExecuteCommandHandler(validTestTransportContext(nil), ExecuteCommandRequest{Slot: 9, CommandFqoid: "/invalid/fqoid", Payload: "payload", Respond: true}, &sliceStream[st2138.CommandResponse]{})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
		if handlerCalled {
			t.Error("handler should not run when fqoid validation fails")
		}
	})

	// respond=false must gobble: the server swaps in a nullStream so anything the
	// handler sends is discarded before it reaches the caller's stream. The
	// handler still runs, still sees respond=false, and its status is preserved.
	t.Run("RespondFalseGobblesSends", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointExecuteCommand, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := 0
		var gotRespond bool
		srv.executeCommandHandlers[9] = func(ctx HandlerContext, req ExecuteCommandRequest, stream Stream[st2138.CommandResponse]) StatusResult {
			handlerCalled++
			gotRespond = req.Respond
			// A naive handler that ignores respond and sends anyway: these must be
			// gobbled by the server, not delivered to the caller's stream.
			if err := stream.Send(st2138.CommandNoResponse()); err != nil {
				t.Errorf("unexpected error from gobbling stream Send: %v", err)
			}
			value, _ := st2138.ToValue(int32(42))
			if err := stream.Send(st2138.CommandValue(value)); err != nil {
				t.Errorf("unexpected error from gobbling stream Send: %v", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.CommandResponse]{}
		status := srv.InvokeExecuteCommandHandler(validTestTransportContext(nil), ExecuteCommandRequest{Slot: 9, CommandFqoid: "test/command", Payload: "payload", Respond: false}, stream)

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if gotRespond != false {
			t.Errorf("expected handler to observe respond=false, got %v", gotRespond)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 0 {
			t.Errorf("expected all sends to be gobbled when respond=false, got %d streamed results", len(stream.Items))
		}
	})

	// respond=true must forward: the handler's sends reach the caller's stream
	// untouched and in order.
	t.Run("RespondTrueForwardsSends", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointExecuteCommand, true, knownCtx, StatusWithCode(StatusCodeOk, ""))

		value, _ := st2138.ToValue(int32(42))
		first := st2138.CommandNoResponse()
		second := st2138.CommandValue(value)
		srv.executeCommandHandlers[9] = func(ctx HandlerContext, req ExecuteCommandRequest, stream Stream[st2138.CommandResponse]) StatusResult {
			if req.Respond != true {
				t.Errorf("expected handler to observe respond=true, got %v", req.Respond)
			}
			if err := stream.Send(first); err != nil {
				t.Errorf("unexpected error from stream Send: %v", err)
			}
			if err := stream.Send(second); err != nil {
				t.Errorf("unexpected error from stream Send: %v", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.CommandResponse]{}
		status := srv.InvokeExecuteCommandHandler(validTestTransportContext(nil), ExecuteCommandRequest{Slot: 9, CommandFqoid: "test/command", Payload: "payload", Respond: true}, stream)

		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 2 {
			t.Fatalf("expected 2 streamed command results when respond=true, got %d", len(stream.Items))
		}
		if stream.Items[0] != first || stream.Items[1] != second {
			t.Error("expected streamed command results to match, in order, what the handler sent")
		}
	})
}

func TestServer_InvokeParamInfoHandler(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		handlerCalled := 0
		srv.paramInfoHandlers[4] = func(ctx HandlerContext, req ParamInfoRequest, stream Stream[st2138.ParamInfo]) StatusResult {
			handlerCalled++
			if req.Slot != 4 {
				t.Errorf("expected slot 4, got %d", req.Slot)
			}
			if req.OidPrefix != "test/param" {
				t.Errorf("expected oidPrefix 'test/param', got %s", req.OidPrefix)
			}
			if !req.Recursive {
				t.Error("expected recursive flag to be passed through as true")
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the handler")
			}
			if err := stream.Send(st2138.NewParamInfo("test/param", nil, st2138.ParamTypeString, "", 0)); err != nil {
				t.Errorf("unexpected Send error: %v", err)
			}
			return StatusWithCode(StatusCodeOk, "")
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "test/param", Recursive: true}, stream)

		if handlerCalled != 1 {
			t.Errorf("expected handler to be called once, got %d", handlerCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 streamed param info entry, got %d", len(stream.Items))
		}
		if got := stream.Items[0].Proto.GetInfo().GetOid(); got != "test/param" {
			t.Errorf("streamed param info oid = %q, want %q", got, "test/param")
		}
	})

	t.Run("InvalidFqoid", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "/invalid/fqoid", Recursive: true}, &sliceStream[st2138.ParamInfo]{})
		if !status.IsError() {
			t.Errorf("expected error status, got %v", status)
		}
		if status.Error != "invalid fqoid: /invalid/fqoid" {
			t.Errorf("expected error message 'invalid fqoid: /invalid/fqoid', got %q", status.Error)
		}
	})

	// With no ParamInfo handler registered, a specific-oid request derives the
	// descriptor from the registered GetComponent handler with kind PARAM. The
	// gate is still evaluated as a ParamInfo request.
	t.Run("DerivesFromGetComponentWhenUnregistered", func(t *testing.T) {
		srv := newTestServer(t, true)
		knownCtx := HandlerContext{Token: &jwt.Token{Raw: "known"}}
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, knownCtx, StatusWithCode(StatusCodeOk, ""))

		paramCalled := 0
		srv.getComponentHandlers[4] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			paramCalled++
			if req.Slot != 4 || req.Fqoid != "volume" || req.Kind != st2138.ComponentKindParam {
				t.Errorf("unexpected args slot=%d fqoid=%q kind=%v", req.Slot, req.Fqoid, req.Kind)
			}
			if ctx.Token != knownCtx.Token {
				t.Error("expected the gate's handler context to be passed through to the GetComponent handler")
			}
			volume, err := st2138.NewParamInt32(42).WithName(st2138.PolyglotText{"en": "Volume"}).Build()
			if err != nil {
				t.Fatalf("expected no error for builder with valid value, got %v", err)
			}
			return Reply(st2138.ParamComponent{Oid: req.Fqoid, Param: volume})
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "volume", Recursive: false}, stream)

		if _, ok := srv.paramInfoHandlers[4]; ok {
			t.Error("expected no ParamInfo handler registered for slot 4")
		}
		if paramCalled != 1 {
			t.Errorf("expected GetComponent handler to be called once, got %d", paramCalled)
		}
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 derived param info entry, got %d", len(stream.Items))
		}
		info := stream.Items[0].Proto.GetInfo()
		if info.GetOid() != "volume" {
			t.Errorf("derived oid = %q, want %q", info.GetOid(), "volume")
		}
		if st2138.ParamType(info.GetType()) != st2138.ParamTypeInt32 {
			t.Errorf("derived type = %v, want INT32", info.GetType())
		}
	})

	// A recursive request flattens the returned param's sub-param subtree into
	// fully-qualified oids, all derived from the single GetComponent result.
	t.Run("DerivesRecursivelyFromGetComponent", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[4] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			if req.Kind != st2138.ComponentKindParam || req.Fqoid != "cfg" {
				t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
			}
			p, err := st2138.NewParamStruct().
				WithParam("number", st2138.NewParamInt32(1)).
				WithParam("text", st2138.NewParamString("hi")).
				Build()
			if err != nil {
				t.Fatalf("expected no error for builder with valid value, got %v", err)
			}
			return Reply(st2138.ParamComponent{Oid: req.Fqoid, Param: p})
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "cfg", Recursive: true}, stream)
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}

		var oids []string
		for _, item := range stream.Items {
			oids = append(oids, item.Proto.GetInfo().GetOid())
		}
		want := []string{"cfg", "cfg/number", "cfg/text"}
		if len(oids) != len(want) {
			t.Fatalf("derived oids = %v, want %v", oids, want)
		}
		for i, w := range want {
			if oids[i] != w {
				t.Errorf("derived oid[%d] = %q, want %q", i, oids[i], w)
			}
		}
	})

	// A registered ParamInfo handler takes precedence: the GetComponent handler must
	// not be consulted even when both are present.
	t.Run("PrefersRegisteredParamInfoOverGetComponent", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.paramInfoHandlers[4] = func(ctx HandlerContext, req ParamInfoRequest, stream Stream[st2138.ParamInfo]) StatusResult {
			if err := stream.Send(st2138.NewParamInfo("volume", nil, st2138.ParamTypeInt32, "", 0)); err != nil {
				return StatusWithCode(StatusCodeInternal, err.Error())
			}
			return StatusWithCode(StatusCodeOk, "")
		}
		srv.getComponentHandlers[4] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			t.Error("GetComponent handler must not be called when a ParamInfo handler is registered")
			return nil, StatusWithCode(StatusCodeInternal, "should not happen")
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "volume", Recursive: false}, stream)
		if status.IsError() {
			t.Errorf("expected OK status, got %v", status)
		}
		if len(stream.Items) != 1 {
			t.Fatalf("expected 1 streamed param info entry, got %d", len(stream.Items))
		}
	})

	// The whole-tree request (oidPrefix == "") is not derivable from single-OID
	// GetComponent, so it stays NotFound even when a GetComponent handler exists.
	t.Run("RootRequestNotDerivable", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[4] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			t.Error("GetComponent handler must not be called for the whole-tree request")
			return nil, StatusWithCode(StatusCodeInternal, "should not happen")
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "", Recursive: true}, stream)
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound for root request, got %v", status.Code)
		}
	})

	// An error from the GetComponent handler propagates unchanged through the derive
	// path.
	t.Run("PropagatesGetComponentErrorWhenDeriving", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		srv.getComponentHandlers[4] = func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
			return nil, StatusWithCode(StatusCodeNotFound, "param not found: volume")
		}

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "volume", Recursive: false}, stream)
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound propagated from GetComponent, got %v", status.Code)
		}
		if len(stream.Items) != 0 {
			t.Errorf("expected nothing streamed on error, got %d items", len(stream.Items))
		}
	})

	// With neither a ParamInfo nor a GetComponent handler registered, the request is
	// a NotFound as before.
	t.Run("NotFoundWhenNeitherRegistered", func(t *testing.T) {
		srv := newTestServer(t, true)
		mockInvokeGateFn(t, srv, EndpointParamInfo, false, HandlerContext{}, StatusWithCode(StatusCodeOk, ""))

		stream := &sliceStream[st2138.ParamInfo]{}
		status := srv.InvokeParamInfoHandler(validTestTransportContext(nil), ParamInfoRequest{Slot: 4, OidPrefix: "volume", Recursive: false}, stream)
		if status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})
}

// TestServer_InvokeEndpointsRouteThroughGate proves that every endpoint actually
// runs through the authorization gate instead of bypassing it: with an invalid
// token the real gate must reject the call, so the endpoint handler and the
// access handler must not run. The gate's own branches (bad token, missing
// scope, access-handler denial) are exercised in detail by
// TestServer_RealInvokeGate; this table only guards the wiring so that a new
// endpoint which forgets to call the gate is caught by assertAllEndpointsCovered.
func TestServer_InvokeEndpointsRouteThroughGate(t *testing.T) {
	invalidContext := TransportContext{AccessToken: "not-a-jwt"}

	tests := []struct {
		endpoint EndpointType
		invoke   func(srv *server, handlerCalled *bool) StatusResult
	}{
		{
			endpoint: EndpointGetSlots,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.slots[0] = struct{}{}
				_, status := srv.GetSlots(invalidContext)
				return status
			},
		},
		{
			endpoint: EndpointGetDevice,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetDeviceHandler(0, func(HandlerContext, GetDeviceRequest, DeviceStream) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeGetDeviceHandler(invalidContext, GetDeviceRequest{Slot: 0}, &sliceStream[st2138.DeviceComponent]{})
			},
		},
		{
			endpoint: EndpointGetValue,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetValueHandler(0, func(HandlerContext, GetValueRequest) (st2138.Value, StatusResult) {
					*handlerCalled = true
					return Reply(st2138.Value{})
				})
				_, status := srv.InvokeGetValueHandler(invalidContext, GetValueRequest{Slot: 0, Fqoid: "test/param"})
				return status
			},
		},
		{
			endpoint: EndpointSetValue,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterSetValueHandler(0, func(HandlerContext, SetValueRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeSetValueHandler(invalidContext, SetValueRequest{Slot: 0, Entries: []SetValueEntry{{Fqoid: "test/param", Value: int32(42)}}})
			},
		},
		{
			endpoint: EndpointGetComponent,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetComponentHandler(0, func(HandlerContext, GetComponentRequest) (st2138.Component, StatusResult) {
					*handlerCalled = true
					return Reply(st2138.ParamComponent{})
				})
				_, status := srv.InvokeGetComponentHandler(invalidContext, GetComponentRequest{Slot: 0, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
				return status
			},
		},
		{
			endpoint: EndpointReadAsset,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterReadAssetHandler(0, func(HandlerContext, ReadAssetRequest, Stream[st2138.Asset]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeReadAssetHandler(invalidContext, ReadAssetRequest{Slot: 0, Fqoid: "test/asset"}, &sliceStream[st2138.Asset]{})
			},
		},
		{
			endpoint: EndpointCreateAsset,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterCreateAssetHandler(0, func(HandlerContext, CreateAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeCreateAssetHandler(invalidContext, CreateAssetRequest{Slot: 0, Fqoid: "test/asset", Asset: st2138.Asset{}})
			},
		},
		{
			endpoint: EndpointUpdateAsset,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterUpdateAssetHandler(0, func(HandlerContext, UpdateAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeUpdateAssetHandler(invalidContext, UpdateAssetRequest{Slot: 0, Fqoid: "test/asset", Asset: st2138.Asset{}})
			},
		},
		{
			endpoint: EndpointDeleteAsset,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterDeleteAssetHandler(0, func(HandlerContext, DeleteAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeDeleteAssetHandler(invalidContext, DeleteAssetRequest{Slot: 0, Fqoid: "test/asset"})
			},
		},
		{
			endpoint: EndpointExecuteCommand,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterExecuteCommandHandler(0, func(HandlerContext, ExecuteCommandRequest, Stream[st2138.CommandResponse]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeExecuteCommandHandler(invalidContext, ExecuteCommandRequest{Slot: 0, CommandFqoid: "test/command", Payload: nil, Respond: false}, &sliceStream[st2138.CommandResponse]{})
			},
		},
		{
			endpoint: EndpointParamInfo,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterParamInfoHandler(0, func(HandlerContext, ParamInfoRequest, Stream[st2138.ParamInfo]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeParamInfoHandler(invalidContext, ParamInfoRequest{Slot: 0, OidPrefix: "test/param", Recursive: false}, &sliceStream[st2138.ParamInfo]{})
			},
		},
		{
			endpoint: EndpointListLanguages,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterListLanguagesHandler(0, func(HandlerContext, ListLanguagesRequest) ([]string, StatusResult) {
					*handlerCalled = true
					return []string{}, StatusWithCode(StatusCodeOk, "")
				})
				_, status := srv.InvokeListLanguagesHandler(invalidContext, ListLanguagesRequest{Slot: 0})
				return status
			},
		},
		{
			endpoint: EndpointReadLanguagePack,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterReadLanguagePackHandler(0, func(HandlerContext, ReadLanguagePackRequest) (LanguagePack, StatusResult) {
					*handlerCalled = true
					return LanguagePack{}, StatusWithCode(StatusCodeOk, "")
				})
				_, status := srv.InvokeReadLanguagePackHandler(invalidContext, ReadLanguagePackRequest{Slot: 0, Language: "es"})
				return status
			},
		},
		{
			endpoint: EndpointCreateLanguagePack,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterCreateLanguagePackHandler(0, func(HandlerContext, CreateLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeCreateLanguagePackHandler(invalidContext, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()})
			},
		},
		{
			endpoint: EndpointUpdateLanguagePack,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterUpdateLanguagePackHandler(0, func(HandlerContext, UpdateLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeUpdateLanguagePackHandler(invalidContext, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()})
			},
		},
		{
			endpoint: EndpointDeleteLanguagePack,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterDeleteLanguagePackHandler(0, func(HandlerContext, DeleteLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeDeleteLanguagePackHandler(invalidContext, DeleteLanguagePackRequest{Slot: 0, Language: "es"})
			},
		},
		{
			endpoint: EndpointConnect,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				conn, status := srv.RegisterTransportConnection(nil, invalidContext)
				if conn != nil {
					t.Errorf("expected no connection when the gate rejects, got %+v", conn)
				}
				return status
			},
		},
		{
			endpoint: EndpointRefreshToken,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				_, status := srv.RefreshToken(invalidContext, "test")
				return status
			},
		},
	}

	covered := make([]EndpointType, 0, len(tests))
	for _, tt := range tests {
		covered = append(covered, tt.endpoint)
	}
	assertAllEndpointsCovered(t, covered)

	for _, tt := range tests {
		t.Run(tt.endpoint.String(), func(t *testing.T) {
			srv := newTestServer(t, true)
			handlerCalled := false
			accessCalled := false
			srv.RegisterAccessHandler(func(EndpointType, HandlerContext) bool {
				accessCalled = true
				return true
			})

			status := tt.invoke(srv, &handlerCalled)

			if status.IsOk() {
				t.Fatal("expected the gate to reject an invalid token, got OK")
			}
			if handlerCalled {
				t.Fatal("endpoint handler must not run when the gate rejects")
			}
			if accessCalled {
				t.Fatal("access handler must not run when the token cannot be resolved")
			}
		})
	}
}

// TestServer_StreamingEndpointsUseShutdownStream proves that every streaming
// endpoint hands its handler a shutdown-aware stream: once the server context is
// cancelled, the next Send fails with context.Canceled even though the inner
// transport stream would happily accept the chunk. This guards against an Invoke
// method forgetting to wrap the stream in shutdownStream.
//
// The table lists every EndpointType so assertAllEndpointsCovered forces a new
// endpoint to be consciously classified: give it a verifyShutdown func if it
// streams chunks to the client, or leave the func nil to declare it
// non-streaming. This keeps the check complete without a hand-maintained
// exclusion list.
func TestServer_StreamingEndpointsUseShutdownStream(t *testing.T) {
	tests := []struct {
		endpoint EndpointType
		// verifyShutdown registers a handler that Sends on the stream it is given
		// and returns the resulting error. It is invoked after the server context
		// has been cancelled. nil marks a non-streaming endpoint.
		verifyShutdown func(t *testing.T, srv *server) error
	}{
		{endpoint: EndpointGetSlots},
		{endpoint: EndpointGetDevice},
		{endpoint: EndpointGetValue},
		{endpoint: EndpointGetComponent},
		{endpoint: EndpointSetValue},
		{endpoint: EndpointReadAsset},
		{endpoint: EndpointCreateAsset},
		{endpoint: EndpointUpdateAsset},
		{endpoint: EndpointDeleteAsset},
		{
			endpoint: EndpointExecuteCommand,
			verifyShutdown: func(t *testing.T, srv *server) error {
				var sendErr error
				srv.RegisterExecuteCommandHandler(0, func(_ HandlerContext, req ExecuteCommandRequest, stream Stream[st2138.CommandResponse]) StatusResult {
					sendErr = stream.Send(st2138.CommandNoResponse())
					return StatusWithCode(StatusCodeOk, "")
				})
				srv.InvokeExecuteCommandHandler(TransportContext{}, ExecuteCommandRequest{Slot: 0, CommandFqoid: "test/command", Payload: nil, Respond: false}, &sliceStream[st2138.CommandResponse]{})
				return sendErr
			},
		},
		{
			endpoint: EndpointParamInfo,
			verifyShutdown: func(t *testing.T, srv *server) error {
				var sendErr error
				srv.RegisterParamInfoHandler(0, func(_ HandlerContext, req ParamInfoRequest, stream Stream[st2138.ParamInfo]) StatusResult {
					sendErr = stream.Send(st2138.NewParamInfo("test/param", nil, st2138.ParamTypeString, "", 0))
					return StatusWithCode(StatusCodeOk, "")
				})
				srv.InvokeParamInfoHandler(TransportContext{}, ParamInfoRequest{Slot: 0, OidPrefix: "test/param", Recursive: false}, &sliceStream[st2138.ParamInfo]{})
				return sendErr
			},
		},
		{endpoint: EndpointConnect},
		{endpoint: EndpointRefreshToken},
		{endpoint: EndpointListLanguages},
		{endpoint: EndpointReadLanguagePack},
		{endpoint: EndpointCreateLanguagePack},
		{endpoint: EndpointUpdateLanguagePack},
		{endpoint: EndpointDeleteLanguagePack},
	}

	covered := make([]EndpointType, 0, len(tests))
	for _, tt := range tests {
		covered = append(covered, tt.endpoint)
	}
	assertAllEndpointsCovered(t, covered)

	for _, tt := range tests {
		if tt.verifyShutdown == nil {
			continue
		}
		t.Run(tt.endpoint.String(), func(t *testing.T) {
			// authz disabled so the handler runs without a token; cancel the server
			// context up front to simulate a shutdown in progress before the Send.
			srv := newTestServer(t, false)
			srv.ctxCancel()

			err := tt.verifyShutdown(t, srv)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected Send to fail with context.Canceled after shutdown, got %v", err)
			}
		})
	}
}

func TestServer_RegisterHeartbeatHandler(t *testing.T) {
	srv := newTestServer(t, true)

	srv.RegisterHeartbeatHandler(0, func(slot uint16) {})

	if srv.heartbeatHandlers[0] == nil {
		t.Error("expected heartbeat handler to be registered for slot 0")
	}
	// there's no invoke function for heartbeat handlers since they're just called by the server on a timer, so we'll just call it directly to test that it works
}

func TestServer_RegisterAccessHandlerNilResetsToAllowAll(t *testing.T) {
	srv := newTestServer(t, true)
	srv.slots[0] = struct{}{}

	srv.RegisterAccessHandler(func(endpointType EndpointType, ctx HandlerContext) bool {
		return false
	})

	_, status := srv.GetSlots(validTestTransportContext(nil))
	if status.Code != StatusCodePermissionDenied {
		t.Fatalf("expected StatusCodePermissionDenied with deny handler, got %v", status.Code)
	}

	srv.RegisterAccessHandler(nil)

	slots, status := srv.GetSlots(validTestTransportContext(nil))
	if status.Code != StatusCodeOk {
		t.Fatalf("expected OK after nil reset to default handler, got %v", status.Code)
	}
	if len(slots) != 1 || slots[0] != 0 {
		t.Errorf("expected slot [0], got %v", slots)
	}
}

func TestServer_GetSlots_InvalidTokenSkipsAccessHandler(t *testing.T) {
	tests := []struct {
		name        string
		accessToken string
	}{
		{name: "missing", accessToken: ""},
		{name: "malformed", accessToken: "not-a-jwt"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, true)
			srv.RegisterAccessHandler(func(endpointType EndpointType, ctx HandlerContext) bool {
				t.Fatal("access handler should not run when token parsing fails")
				return true
			})

			slots, status := srv.GetSlots(TransportContext{AccessToken: tt.accessToken})

			if status.Code != StatusCodeUnauthenticated {
				t.Errorf("expected UNAUTHENTICATED, got %v", status.Code)
			}
			if slots != nil {
				t.Errorf("expected no slots when token parsing fails, got %v", slots)
			}
		})
	}
}

func TestServer_AuthzDisabledSkipsAccessHandlerAndAllowsScopedHandlerChecks(t *testing.T) {
	srv := newTestServer(t, false)
	handlerCalled := false
	accessCalled := false

	srv.RegisterAccessHandler(func(endpointType EndpointType, ctx HandlerContext) bool {
		accessCalled = true
		return false
	})
	srv.RegisterGetValueHandler(0, func(ctx HandlerContext, req GetValueRequest) (st2138.Value, StatusResult) {
		handlerCalled = true
		if !ctx.HasReadScope(st2138.ScopeCfg) {
			return ReplyError[st2138.Value](StatusCodePermissionDenied, "configuration scope required")
		}
		return Reply(st2138.Value{})
	})

	_, status := srv.InvokeGetValueHandler(TransportContext{}, GetValueRequest{Slot: 0, Fqoid: "test/param"})

	if accessCalled {
		t.Fatal("access handler should not run when authz is disabled")
	}
	if !handlerCalled {
		t.Fatal("endpoint handler should run when authz is disabled")
	}
	if status.Code != StatusCodeOk {
		t.Errorf("expected OK, got %v", status.Code)
	}
}

func TestServer_AuthzDisabledHandlerContextGrantsAllScopes(t *testing.T) {
	srv := newTestServer(t, false)

	ctx, status := srv.resolveHandlerContext(TransportContext{})
	if status.Code != StatusCodeOk {
		t.Fatalf("expected OK, got %v", status)
	}
	if !ctx.HasReadScope(st2138.ScopeCfg) {
		t.Fatal("expected HasReadScope to succeed when authz is disabled")
	}
	if !ctx.HasWriteScope(st2138.ScopeCfg) {
		t.Fatal("expected HasWriteScope to succeed when authz is disabled")
	}
	if !ctx.HasAnyReadScope() || !ctx.HasAnyWriteScope() {
		t.Fatal("expected HasAnyReadScope and HasAnyWriteScope to succeed when authz is disabled")
	}

	srv.RegisterGetValueHandler(0, func(ctx HandlerContext, req GetValueRequest) (st2138.Value, StatusResult) {
		if !ctx.HasReadScope(st2138.ScopeCfg) {
			return ReplyError[st2138.Value](StatusCodePermissionDenied, "configuration scope required")
		}
		return Reply(st2138.Value{})
	})

	_, status = srv.InvokeGetValueHandler(TransportContext{}, GetValueRequest{Slot: 0, Fqoid: "test/param"})
	if status.Code != StatusCodeOk {
		t.Errorf("expected handler scope check to pass when authz is disabled, got %v", status.Code)
	}
}

func TestServer_AuthzDisabledAllowsRequestsWithoutToken(t *testing.T) {
	tests := []struct {
		endpoint          EndpointType
		invoke            func(*server, *bool) StatusResult
		expectHandlerCall bool
	}{
		{
			endpoint: EndpointGetSlots,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.slots[0] = struct{}{}
				slots, status := srv.GetSlots(TransportContext{})
				if status.Code == StatusCodeOk && (len(slots) != 1 || slots[0] != 0) {
					t.Fatalf("GetSlots: expected [0], got %v", slots)
				}
				return status
			},
		},
		{
			endpoint:          EndpointGetDevice,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetDeviceHandler(0, func(ctx HandlerContext, req GetDeviceRequest, stream DeviceStream) StatusResult {
					*handlerCalled = true
					d, err := st2138.NewDevice(0).Build()
					if err != nil {
						return StatusError(err)
					}
					if err := stream.SendDevice(d); err != nil {
						return StatusError(err)
					}
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeGetDeviceHandler(TransportContext{}, GetDeviceRequest{Slot: 0}, &sliceStream[st2138.DeviceComponent]{})
			},
		},
		{
			endpoint:          EndpointGetValue,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetValueHandler(0, func(ctx HandlerContext, req GetValueRequest) (st2138.Value, StatusResult) {
					*handlerCalled = true
					return Reply(st2138.Value{})
				})
				_, status := srv.InvokeGetValueHandler(TransportContext{}, GetValueRequest{Slot: 0, Fqoid: "test/param"})
				return status
			},
		},
		{
			endpoint:          EndpointSetValue,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterSetValueHandler(0, func(ctx HandlerContext, req SetValueRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeSetValueHandler(TransportContext{}, SetValueRequest{Slot: 0, Entries: []SetValueEntry{{Fqoid: "test/param", Value: int32(42)}}})
			},
		},
		{
			endpoint:          EndpointGetComponent,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterGetComponentHandler(0, func(ctx HandlerContext, req GetComponentRequest) (st2138.Component, StatusResult) {
					*handlerCalled = true
					proto, err := st2138.NewParamInt32(1).Build()
					if err != nil {
						return ReplyError[st2138.Component](StatusCodeInternal, err.Error())
					}
					return Reply(st2138.ParamComponent{Param: st2138.Param{Proto: proto.Proto}})
				})
				_, status := srv.InvokeGetComponentHandler(TransportContext{}, GetComponentRequest{Slot: 0, Fqoid: "test/param", Kind: st2138.ComponentKindParam})
				return status
			},
		},
		{
			endpoint:          EndpointReadAsset,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterReadAssetHandler(0, func(ctx HandlerContext, req ReadAssetRequest, stream Stream[st2138.Asset]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeReadAssetHandler(TransportContext{}, ReadAssetRequest{Slot: 0, Fqoid: "test/asset"}, &sliceStream[st2138.Asset]{})
			},
		},
		{
			endpoint:          EndpointCreateAsset,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterCreateAssetHandler(0, func(ctx HandlerContext, req CreateAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeCreateAssetHandler(TransportContext{}, CreateAssetRequest{Slot: 0, Fqoid: "test/asset", Asset: st2138.Asset{}})
			},
		},
		{
			endpoint:          EndpointUpdateAsset,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterUpdateAssetHandler(0, func(ctx HandlerContext, req UpdateAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeUpdateAssetHandler(TransportContext{}, UpdateAssetRequest{Slot: 0, Fqoid: "test/asset", Asset: st2138.Asset{}})
			},
		},
		{
			endpoint:          EndpointDeleteAsset,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterDeleteAssetHandler(0, func(ctx HandlerContext, req DeleteAssetRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeDeleteAssetHandler(TransportContext{}, DeleteAssetRequest{Slot: 0, Fqoid: "test/asset"})
			},
		},
		{
			endpoint:          EndpointExecuteCommand,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterExecuteCommandHandler(0, func(HandlerContext, ExecuteCommandRequest, Stream[st2138.CommandResponse]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeExecuteCommandHandler(TransportContext{}, ExecuteCommandRequest{Slot: 0, CommandFqoid: "test/command", Payload: nil, Respond: false}, &sliceStream[st2138.CommandResponse]{})
			},
		},
		{
			endpoint:          EndpointParamInfo,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterParamInfoHandler(0, func(ctx HandlerContext, req ParamInfoRequest, stream Stream[st2138.ParamInfo]) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeParamInfoHandler(TransportContext{}, ParamInfoRequest{Slot: 0, OidPrefix: "test/param", Recursive: false}, &sliceStream[st2138.ParamInfo]{})
			},
		},
		{
			endpoint:          EndpointListLanguages,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterListLanguagesHandler(0, func(ctx HandlerContext, req ListLanguagesRequest) ([]string, StatusResult) {
					*handlerCalled = true
					return []string{}, StatusWithCode(StatusCodeOk, "")
				})
				_, status := srv.InvokeListLanguagesHandler(TransportContext{}, ListLanguagesRequest{Slot: 0})
				return status
			},
		},
		{
			endpoint:          EndpointReadLanguagePack,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterReadLanguagePackHandler(0, func(ctx HandlerContext, req ReadLanguagePackRequest) (LanguagePack, StatusResult) {
					*handlerCalled = true
					return LanguagePack{}, StatusWithCode(StatusCodeOk, "")
				})
				_, status := srv.InvokeReadLanguagePackHandler(TransportContext{}, ReadLanguagePackRequest{Slot: 0, Language: "es"})
				return status
			},
		},
		{
			endpoint:          EndpointCreateLanguagePack,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterCreateLanguagePackHandler(0, func(ctx HandlerContext, req CreateLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeCreateLanguagePackHandler(TransportContext{}, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()})
			},
		},
		{
			endpoint:          EndpointUpdateLanguagePack,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterUpdateLanguagePackHandler(0, func(ctx HandlerContext, req UpdateLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeUpdateLanguagePackHandler(TransportContext{}, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()})
			},
		},
		{
			endpoint:          EndpointDeleteLanguagePack,
			expectHandlerCall: true,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.RegisterDeleteLanguagePackHandler(0, func(ctx HandlerContext, req DeleteLanguagePackRequest) StatusResult {
					*handlerCalled = true
					return StatusWithCode(StatusCodeOk, "")
				})
				return srv.InvokeDeleteLanguagePackHandler(TransportContext{}, DeleteLanguagePackRequest{Slot: 0, Language: "es"})
			},
		},
		{
			endpoint: EndpointConnect,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				srv.connectionQueue = &stubConnectionQueue{
					tb: t,
					registerOwnedFn: func(owner any, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult) {
						return &Connection{ID: 1}, StatusWithCode(StatusCodeOk, "")
					},
				}
				conn, status := srv.RegisterTransportConnection(nil, TransportContext{})
				if status.Code == StatusCodeOk && conn == nil {
					t.Fatal("RegisterTransportConnection: expected connection without token")
				}
				return status
			},
		},
		{
			// authz disabled: RefreshToken returns immediately, with no gate,
			// access handler or token check, and reports the client as connected.
			endpoint: EndpointRefreshToken,
			invoke: func(srv *server, handlerCalled *bool) StatusResult {
				result, status := srv.RefreshToken(TransportContext{}, "test")
				if want := (&protos.ConnectionStatus{Connected: true}); !proto.Equal(result.Proto, want) {
					t.Fatalf("RefreshToken: expected %v, got %v", want, result.Proto)
				}
				return status
			},
		},
	}

	endpoints := []EndpointType{}
	for _, tt := range tests {
		endpoints = append(endpoints, tt.endpoint)
	}
	assertAllEndpointsCovered(t, endpoints)

	for _, tt := range tests {
		t.Run(tt.endpoint.String(), func(t *testing.T) {
			srv := newTestServer(t, false)
			handlerCalled := false
			accessCalled := false
			srv.RegisterAccessHandler(func(endpointType EndpointType, ctx HandlerContext) bool {
				accessCalled = true
				return false
			})

			status := tt.invoke(srv, &handlerCalled)

			if accessCalled {
				t.Fatal("access handler should not run when authz is disabled")
			}
			if tt.expectHandlerCall && !handlerCalled {
				t.Fatal("endpoint handler should run when authz is disabled")
			}
			if !tt.expectHandlerCall && handlerCalled {
				t.Fatal("endpoint handler unexpectedly ran")
			}
			if status.Code != StatusCodeOk {
				t.Fatalf("expected OK without token, got %v (%s)", status.Code, status.Error)
			}
		})
	}
}

var _ connectionQueueInterface = (*stubConnectionQueue)(nil)

type stubConnectionQueue struct {
	tb              testing.TB
	setMaxFn        func(max int)
	registerOwnedFn func(owner any, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult)
	deregisterFn    func(connID int)
	refreshFn       func(identity connectionIdentity, expiry time.Time, refreshed HandlerContext) int
	notifyFn        func(update *protos.PushUpdates, scope string)
	shutdownFn      func(ctx context.Context)
	shutdownOwnerFn func(ctx context.Context, owner any)
	shutdownConnFn  func(ctx context.Context, conn *Connection)
	countFn         func() int
}

func (s *stubConnectionQueue) setMaxConnections(max int) {
	if s.setMaxFn != nil {
		s.setMaxFn(max)
	} else {
		s.tb.Fatalf("setMaxConnections called on stubConnectionQueue without setMaxFn defined")
	}
}

func (s *stubConnectionQueue) registerOwnedConnection(owner Transport, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult) {
	if s.registerOwnedFn != nil {
		return s.registerOwnedFn(owner, handlerContext, initialUpdate)
	}
	s.tb.Fatalf("registerOwnedConnection called on stubConnectionQueue without registerOwnedFn defined")
	return nil, StatusResult{Code: StatusCodeInternal}
}

func (s *stubConnectionQueue) deregisterConnection(connID int) {
	if s.deregisterFn != nil {
		s.deregisterFn(connID)
	} else {
		s.tb.Fatalf("deregisterConnection called on stubConnectionQueue without deregisterFn defined")
	}
}

func (s *stubConnectionQueue) refreshConnections(identity connectionIdentity, expiry time.Time, refreshed HandlerContext) int {
	if s.refreshFn != nil {
		return s.refreshFn(identity, expiry, refreshed)
	}
	s.tb.Fatalf("refreshConnections called on stubConnectionQueue without refreshFn defined")
	return 0
}

func (s *stubConnectionQueue) notifyUpdate(update *protos.PushUpdates, scope string) {
	if s.notifyFn != nil {
		s.notifyFn(update, scope)
	} else {
		s.tb.Fatalf("notifyUpdate called on stubConnectionQueue without notifyFn defined")
	}
}

func (s *stubConnectionQueue) shutdown(ctx context.Context) {
	if s.shutdownFn != nil {
		s.shutdownFn(ctx)
	} else {
		s.tb.Fatalf("shutdown called on stubConnectionQueue without shutdownFn defined")
	}
}

func (s *stubConnectionQueue) shutdownOwner(ctx context.Context, owner Transport) {
	if s.shutdownOwnerFn != nil {
		s.shutdownOwnerFn(ctx, owner)
	} else {
		s.tb.Fatalf("shutdownOwner called on stubConnectionQueue without shutdownOwnerFn defined")
	}
}

func (s *stubConnectionQueue) shutdownConnection(ctx context.Context, conn *Connection) {
	if s.shutdownConnFn != nil {
		s.shutdownConnFn(ctx, conn)
	} else {
		s.tb.Fatalf("shutdownConnection called on stubConnectionQueue without shutdownConnFn defined")
	}
}

func (s *stubConnectionQueue) connectionCount() int {
	if s.countFn != nil {
		return s.countFn()
	}
	s.tb.Fatalf("connectionCount called on stubConnectionQueue without countFn defined")
	return 0
}

func TestServer_DeregisterConnection_Passthrough(t *testing.T) {
	called := false
	lastConnID := 0
	srv := newTestServer(t, true)
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		deregisterFn: func(connID int) {
			called = true
			lastConnID = connID
		},
	}

	srv.DeregisterConnection(42)

	if !called {
		t.Error("expected deregisterConnection to be called on connection queue")
	}
	if lastConnID != 42 {
		t.Errorf("expected connID 42, got %d", lastConnID)
	}
}

// TestServer_RegisterTransportConnection_TokenExpiry verifies that registering a transport connection
// reads the "exp" claim from the access token and stores it on the connection, plus any configured validator leeway.
// With authz disabled the token is not validated, so no expiry is stored and the connection never expires
func TestServer_RegisterTransportConnection_TokenExpiry(t *testing.T) {
	getTokenString := func(t *testing.T, exp time.Time) string {
		t.Helper()
		token := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
			"sub":   "test-user",
			"azp":   "test-client",
			"scope": st2138.ScopeMon,
			"exp":   float64(exp.Unix()),
		})
		signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		return signed
	}

	// Creates a new server with authz enabled and the given leeway
	newServerWithLeeway := func(t *testing.T, leeway time.Duration) *server {
		t.Helper()
		built, err := NewServer(ServerOptions{
			AuthzEnabled: true,
			JwtOptions: JwtValidationOptions{
				InsecureSkipSignatureValidation: true,
				Leeway:                          leeway,
			},
		})
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		srv := built.(*server)
		t.Cleanup(func() { srv.Shutdown(context.Background()) })
		return srv
	}

	t.Run("authz enabled stores token expiry", func(t *testing.T) {
		exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		srv := newServerWithLeeway(t, 0)

		conn, status := srv.RegisterTransportConnection(nil, TransportContext{AccessToken: getTokenString(t, exp)})
		if status.Code != StatusCodeOk {
			t.Fatalf("register: code %v (%s)", status.Code, status.Error)
		}
		t.Cleanup(func() { srv.DeregisterConnection(conn.ID) })

		got := srv.connectionQueue.(*connectionQueue).getConnectionExpiry(conn)
		if !got.Equal(exp) {
			t.Fatalf("expiry = %v, want %v", got, exp)
		}
	})

	t.Run("authz enabled adds the validator leeway", func(t *testing.T) {
		leeway := 30 * time.Second
		exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		srv := newServerWithLeeway(t, leeway)

		conn, status := srv.RegisterTransportConnection(nil, TransportContext{AccessToken: getTokenString(t, exp)})
		if status.Code != StatusCodeOk {
			t.Fatalf("register: code %v (%s)", status.Code, status.Error)
		}
		t.Cleanup(func() { srv.DeregisterConnection(conn.ID) })

		want := exp.Add(leeway)
		got := srv.connectionQueue.(*connectionQueue).getConnectionExpiry(conn)
		if !got.Equal(want) {
			t.Fatalf("expiry = %v, want %v", got, want)
		}
	})

	t.Run("authz disabled does not store token expiry", func(t *testing.T) {
		exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		srv := newTestServer(t, false)
		t.Cleanup(func() { srv.Shutdown(context.Background()) })

		conn, status := srv.RegisterTransportConnection(nil, TransportContext{AccessToken: getTokenString(t, exp)})
		if status.Code != StatusCodeOk {
			t.Fatalf("register: code %v (%s)", status.Code, status.Error)
		}
		t.Cleanup(func() { srv.DeregisterConnection(conn.ID) })

		got := srv.connectionQueue.(*connectionQueue).getConnectionExpiry(conn)
		if !got.IsZero() {
			t.Fatalf("expiry = %v, want zero", got)
		}
	})
}

func TestServer_RegisterTransportConnection_Passthrough(t *testing.T) {
	called := false
	transport := &stubTransport{tb: t}
	srv := newTestServer(t, true)
	srv.slots[0] = struct{}{}
	srv.slots[5] = struct{}{}
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		registerOwnedFn: func(gotTransport any, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult) {
			called = true
			if gotTransport != transport {
				t.Error("expected transport owner to be passed through")
			}
			if !handlerContext.HasWriteScope(st2138.ScopeOp) {
				t.Errorf("expected handler context to be passed through, got %v", handlerContext.writeScopes)
			}
			if initialUpdate == nil {
				t.Fatal("expected initial update, got nil")
			}
			if initialUpdate.GetSlotsAdded() == nil {
				t.Fatal("expected SlotsAdded update to have SlotsAdded field, got nil")
			}
			slots := initialUpdate.GetSlotsAdded().GetSlots()
			slices.Sort(slots)
			if !slices.Equal(slots, []uint32{0, 5}) {
				t.Errorf("expected slots [0, 5], got %v", slots)
			}
			return &Connection{
				ID:      78,
				Updates: make(chan *protos.PushUpdates, 10),
				Done:    make(chan struct{}),
			}, StatusResult{Code: StatusCodeOk}
		},
	}

	conn, status := srv.RegisterTransportConnection(transport, validTestTransportContext(nil))

	if !called {
		t.Error("expected registerOwnedConnection to be called on connection queue")
	}
	if status.Code != StatusCodeOk {
		t.Errorf("expected OK status, got %v", status.Code)
	}
	if conn == nil || conn.ID != 78 {
		t.Errorf("expected connection ID 78, got %+v", conn)
	}
}

func TestServer_RegisterTransportConnection_Failed(t *testing.T) {
	srv := newTestServer(t, true)
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		registerOwnedFn: func(gotOwner any, handlerContext HandlerContext, initialUpdate *protos.PushUpdates) (*Connection, StatusResult) {
			return nil, StatusResult{Code: StatusCodeResourceExhausted, Error: "queue full"}
		},
	}

	conn, status := srv.RegisterTransportConnection(nil, validTestTransportContext(nil))

	if status.Code != StatusCodeResourceExhausted {
		t.Errorf("expected StatusCodeResourceExhausted on registration failure, got %v", status.Code)
	}
	if conn != nil {
		t.Errorf("expected nil connection on registration failure, got %+v", conn)
	}
}

func TestServer_RegisterTransportConnection_IdentityDerivationFailed(t *testing.T) {
	// A valid token that carries no sid, sub or azp/client_id cannot yield a connection identity
	signed, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"scope": st2138.ScopeMon}).
		SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	srv := newTestServer(t, true)
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		registerOwnedFn: func(any, HandlerContext, *protos.PushUpdates) (*Connection, StatusResult) {
			t.Error("connection must not be registered when identity derivation fails")
			return nil, StatusResult{Code: StatusCodeOk}
		},
	}

	conn, status := srv.RegisterTransportConnection(nil, TransportContext{AccessToken: signed})

	if status.Code != StatusCodeUnauthenticated {
		t.Errorf("expected StatusCodeUnauthenticated, got %v", status.Code)
	}
	if conn != nil {
		t.Errorf("expected nil connection, got %+v", conn)
	}
}

func TestServer_RefreshToken(t *testing.T) {
	type refreshEnv struct {
		srv *server
		cq  *connectionQueue
	}

	// newEnv returns an authorization-enabled server over a real connection
	// queue with the background sweeper off.
	newEnv := func(t *testing.T, leeway time.Duration) *refreshEnv {
		t.Helper()

		built, err := NewServer(ServerOptions{
			AuthzEnabled: true,
			JwtOptions: JwtValidationOptions{
				InsecureSkipSignatureValidation: true,
				Leeway:                          leeway,
			},
		})

		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}

		srv := built.(*server)
		t.Cleanup(srv.ctxCancel)

		cq := newConnectionQueueWithOptions(100, nil, withExpirySweepInterval(0), withExpiryGracePeriod(time.Second)).(*connectionQueue)
		stopQueueOnCleanup(t, cq)
		srv.connectionQueue = cq

		return &refreshEnv{srv: srv, cq: cq}
	}

	// connect opens a connection with the given token, as a transport's Connect does.
	connect := func(t *testing.T, env *refreshEnv, token string) *Connection {
		t.Helper()

		conn, status := env.srv.RegisterTransportConnection(nil, TransportContext{AccessToken: token})
		if !status.IsOk() || conn == nil {
			t.Fatalf("RegisterTransportConnection: conn=%v status=%+v", conn, status)
		}

		t.Cleanup(func() { env.srv.DeregisterConnection(conn.ID) })
		return conn
	}

	// userClaims builds claims for a "sub + azp" identity.
	userClaims := func(sub string, exp time.Time) jwt.MapClaims {
		return jwt.MapClaims{"sub": sub, "azp": "test-client", "scope": st2138.ScopeMon, "exp": float64(exp.Unix())}
	}

	sign := func(t *testing.T, claims jwt.MapClaims) string {
		t.Helper()

		signed, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)

		if err != nil {
			t.Fatalf("sign token: %v", err)
		}

		return signed
	}

	// forbiddenQueue returns a queue that fails the test if refreshConnections is
	// reached, proving a rejected request never gets that far.
	forbiddenQueue := func(t *testing.T) *stubConnectionQueue {
		return &stubConnectionQueue{
			tb: t,
			refreshFn: func(connectionIdentity, time.Time, HandlerContext) int {
				t.Error("refreshConnections must not be called for a rejected request")
				return 0
			},
		}
	}

	t.Run("authz disabled returns connected without checking the token", func(t *testing.T) {
		srv := newTestServer(t, false)

		result, status := srv.RefreshToken(TransportContext{AccessToken: ""}, "test")
		if !status.IsOk() {
			t.Fatalf("status = %+v, want OK", status)
		}
		if want := (&protos.ConnectionStatus{Connected: true}); !proto.Equal(result.Proto, want) {
			t.Fatalf("result = %v, want %v", result.Proto, want)
		}
	})

	t.Run("gate rejection returns its status", func(t *testing.T) {
		env := newEnv(t, 0)
		env.srv.connectionQueue = forbiddenQueue(t)
		env.srv.RegisterAccessHandler(func(EndpointType, HandlerContext) bool { return false })

		result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, userClaims("alice", time.Now().Add(time.Hour)))}, "test")

		if status.Code != StatusCodePermissionDenied {
			t.Fatalf("status.Code = %v (%s), want PermissionDenied", status.Code, status.Error)
		}
		if result.Proto != nil {
			t.Fatalf("result = %v, want no proto", result.Proto)
		}
	})

	t.Run("identity derivation failure returns Unauthenticated", func(t *testing.T) {
		env := newEnv(t, 0)
		env.srv.connectionQueue = forbiddenQueue(t)

		// a valid, unexpired token with a read scope but no sid, sub or client id
		token := sign(t, jwt.MapClaims{"scope": st2138.ScopeMon, "exp": float64(time.Now().Add(time.Hour).Unix())})
		result, status := env.srv.RefreshToken(TransportContext{AccessToken: token}, "test")

		if status.Code != StatusCodeUnauthenticated {
			t.Fatalf("status.Code = %v (%s), want Unauthenticated", status.Code, status.Error)
		}
		if result.Proto != nil {
			t.Fatalf("result = %v, want no proto", result.Proto)
		}
	})

	t.Run("success returns the raw exp claim and stores it with the leeway", func(t *testing.T) {
		const leeway = 30 * time.Second
		env := newEnv(t, leeway)
		exp := time.Now().Add(time.Hour).Truncate(time.Second)

		conn := connect(t, env, sign(t, userClaims("alice", exp.Add(-time.Minute))))

		result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, userClaims("alice", exp))}, "test")
		if !status.IsOk() {
			t.Fatalf("status = %+v, want OK", status)
		}

		if want := (&protos.ConnectionStatus{Connected: true, Exp: uint64(exp.Unix())}); !proto.Equal(result.Proto, want) {
			t.Fatalf("result = %v, want %v", result.Proto, want)
		}

		// The connection keeps the same effective expiry Connect would have stored.
		if got, want := env.cq.getConnectionExpiry(conn), exp.Add(leeway); !got.Equal(want) {
			t.Fatalf("stored expiry = %v, want exp plus leeway %v", got, want)
		}
	})

	// Each subtest registers a connection with one token and refreshes with
	// another whose identity differs. The refresh must report not connected and
	// leave the connection alone.
	t.Run("never extends a connection of another identity", func(t *testing.T) {
		t.Run("another session of the same sub", func(t *testing.T) {
			env := newEnv(t, 0)
			originalExp := time.Now().Add(time.Minute).Truncate(time.Second)

			conn := connect(t, env, sign(t, jwt.MapClaims{
				"sid": "session-1", "sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Unix()),
			}))

			result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, jwt.MapClaims{
				"sid": "session-2", "sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Add(time.Hour).Unix()),
			})}, "test")

			if !status.IsOk() {
				t.Fatalf("status = %+v, want OK", status)
			}
			if want := (&protos.ConnectionStatus{Connected: false}); !proto.Equal(result.Proto, want) {
				t.Fatalf("result = %v, want %v", result.Proto, want)
			}
			if got := env.cq.getConnectionExpiry(conn); !got.Equal(originalExp) {
				t.Fatalf("stored expiry = %v, want unchanged %v", got, originalExp)
			}
		})

		t.Run("another client of the same sub", func(t *testing.T) {
			env := newEnv(t, 0)
			originalExp := time.Now().Add(time.Minute).Truncate(time.Second)

			conn := connect(t, env, sign(t, jwt.MapClaims{
				"sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Unix()),
			}))

			result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, jwt.MapClaims{
				"sub": "alice", "azp": "client-2",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Add(time.Hour).Unix()),
			})}, "test")

			if !status.IsOk() {
				t.Fatalf("status = %+v, want OK", status)
			}
			if want := (&protos.ConnectionStatus{Connected: false}); !proto.Equal(result.Proto, want) {
				t.Fatalf("result = %v, want %v", result.Proto, want)
			}
			if got := env.cq.getConnectionExpiry(conn); !got.Equal(originalExp) {
				t.Fatalf("stored expiry = %v, want unchanged %v", got, originalExp)
			}
		})

		t.Run("another sub of the same client", func(t *testing.T) {
			env := newEnv(t, 0)
			originalExp := time.Now().Add(time.Minute).Truncate(time.Second)

			conn := connect(t, env, sign(t, jwt.MapClaims{
				"sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Unix()),
			}))

			result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, jwt.MapClaims{
				"sub": "bob", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Add(time.Hour).Unix()),
			})}, "test")

			if !status.IsOk() {
				t.Fatalf("status = %+v, want OK", status)
			}
			if want := (&protos.ConnectionStatus{Connected: false}); !proto.Equal(result.Proto, want) {
				t.Fatalf("result = %v, want %v", result.Proto, want)
			}
			if got := env.cq.getConnectionExpiry(conn); !got.Equal(originalExp) {
				t.Fatalf("stored expiry = %v, want unchanged %v", got, originalExp)
			}
		})

		t.Run("sid token against a sub and client id connection", func(t *testing.T) {
			env := newEnv(t, 0)
			originalExp := time.Now().Add(time.Minute).Truncate(time.Second)

			conn := connect(t, env, sign(t, jwt.MapClaims{
				"sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Unix()),
			}))

			result, status := env.srv.RefreshToken(TransportContext{AccessToken: sign(t, jwt.MapClaims{
				"sid": "session-1", "sub": "alice", "azp": "client-1",
				"scope": st2138.ScopeMon, "exp": float64(originalExp.Add(time.Hour).Unix()),
			})}, "test")

			if !status.IsOk() {
				t.Fatalf("status = %+v, want OK", status)
			}
			if want := (&protos.ConnectionStatus{Connected: false}); !proto.Equal(result.Proto, want) {
				t.Fatalf("result = %v, want %v", result.Proto, want)
			}
			if got := env.cq.getConnectionExpiry(conn); !got.Equal(originalExp) {
				t.Fatalf("stored expiry = %v, want unchanged %v", got, originalExp)
			}
		})
	})
}

func TestServer_SetMaxConnections_Passthrough(t *testing.T) {
	called := false
	lastMax := 0
	srv := newTestServer(t, true)
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		setMaxFn: func(max int) {
			called = true
			lastMax = max
		},
	}

	srv.SetMaxConnections(321)

	if !called {
		t.Error("expected setMaxConnections to be called on connection queue")
	}
	if lastMax != 321 {
		t.Errorf("expected max 321, got %d", lastMax)
	}
}

func TestServer_ShutdownTransportConnections_Passthrough(t *testing.T) {
	called := false
	transport := &stubTransport{tb: t}
	srv := newTestServer(t, true)
	srv.maxShutdownWait = 100 * time.Millisecond
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		shutdownOwnerFn: func(ctx context.Context, gotOwner any) {
			called = true
			assertContextDeadlineWithin(t, ctx, srv.maxShutdownWait)
			if gotOwner != transport {
				t.Errorf("expected transport %v, got %v", transport, gotOwner)
			}
		},
	}

	srv.ShutdownTransportConnections(context.Background(), transport)

	if !called {
		t.Error("expected shutdown to be called on connection queue")
	}
}

func TestServer_ConnectionCount_Passthrough(t *testing.T) {
	srv := newTestServer(t, true)
	srv.connectionQueue = &stubConnectionQueue{
		tb: t,
		countFn: func() int {
			return 5
		},
	}

	count := srv.ConnectionCount()

	if count != 5 {
		t.Errorf("expected connection count 5, got %d", count)
	}
}

func TestServer_BroadcastUpdate_Normal(t *testing.T) {
	srv := newTestServer(t, true)

	// Register a connection
	conn, status := srv.RegisterTransportConnection(nil, validTestTransportContext(nil))
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register connection: %v", status)
	}
	defer srv.DeregisterConnection(conn.ID)

	select {
	// read off the initial update
	case _ = <-conn.Updates:
	default:
		t.Fatal("expected initial update on new connection")
	}

	// Broadcast an update
	srv.BroadcastUpdate(0, "test/param", int32(42), st2138.ScopeOp)

	// Verify the update was received
	select {
	case update := <-conn.Updates:
		if update.Slot != 0 {
			t.Errorf("expected slot 0, got %d", update.Slot)
		}
		pv, ok := update.Kind.(*protos.PushUpdates_Value)
		if !ok {
			t.Fatal("expected PushUpdates_Value")
		}
		if pv.Value.GetOid() != "test/param" {
			t.Errorf("expected oid 'test/param', got '%s'", pv.Value.GetOid())
		}
		if pv.Value.GetValue().GetInt32Value() != 42 {
			t.Errorf("expected value 42, got %d", pv.Value.GetValue().GetInt32Value())
		}
	case <-time.After(time.Second):
		t.Fatal("did not receive broadcast update")
	}
}

func TestServer_BroadcastUpdate_FiltersConnectionsByScope(t *testing.T) {
	srv := newTestServer(t, true)

	matchingConn, status := srv.RegisterTransportConnection(nil, validTestTransportContext(nil))
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register matching connection: %v", status)
	}
	defer srv.DeregisterConnection(matchingConn.ID)

	nonMatchingConn, status := srv.RegisterTransportConnection(nil, TransportContext{
		AccessToken: validTestJWTWithCfgScope,
	})
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register non-matching connection: %v", status)
	}
	defer srv.DeregisterConnection(nonMatchingConn.ID)

	for _, conn := range []*Connection{matchingConn, nonMatchingConn} {
		select {
		case <-conn.Updates:
		default:
			t.Fatal("expected initial update on new connection")
		}
	}

	srv.BroadcastUpdate(0, "test/param", int32(42), st2138.ScopeOp)

	select {
	case <-matchingConn.Updates:
	case <-time.After(time.Second):
		t.Fatal("matching connection did not receive broadcast update")
	}

	select {
	case <-nonMatchingConn.Updates:
		t.Fatal("non-matching connection should not receive broadcast update")
	default:
	}
}

func TestServer_BroadcastUpdate_AuthzDisabledBypassesScopeFilter(t *testing.T) {
	srv := newTestServer(t, false)

	matchingConn, status := srv.RegisterTransportConnection(nil, validTestTransportContext(nil))
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register matching connection: %v", status)
	}
	defer srv.DeregisterConnection(matchingConn.ID)

	noScopeConn, status := srv.RegisterTransportConnection(nil, TransportContext{
		AccessToken: validTestJWTWithoutExecuteCommandScope,
	})
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register no-scope connection: %v", status)
	}
	defer srv.DeregisterConnection(noScopeConn.ID)

	for _, conn := range []*Connection{matchingConn, noScopeConn} {
		select {
		case <-conn.Updates:
		default:
			t.Fatal("expected initial update on new connection")
		}
	}

	srv.BroadcastUpdate(0, "test/param", int32(42), st2138.ScopeOp)

	for _, conn := range []*Connection{matchingConn, noScopeConn} {
		select {
		case <-conn.Updates:
		case <-time.After(time.Second):
			t.Fatal("connection did not receive broadcast update")
		}
	}
}

func TestServer_BroadcastUpdate_InvalidValue(t *testing.T) {
	srv := newTestServer(t, true)

	conn, status := srv.RegisterTransportConnection(nil, validTestTransportContext(nil))
	if status.Code != StatusCodeOk {
		t.Fatalf("Failed to register connection: %v", status)
	}
	defer srv.DeregisterConnection(conn.ID)

	select {
	// read off the initial update
	case _ = <-conn.Updates:
	default:
		t.Fatal("expected initial update on new connection")
	}

	// Try to broadcast an invalid value (bool is not supported by ToProto)
	srv.BroadcastUpdate(0, "test/param", true, st2138.ScopeOp)

	// Should not receive update (logged error instead)
	select {
	case <-conn.Updates:
		t.Error("should not have received update for invalid value")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestServer_StartHeartbeat_InvalidInterval(t *testing.T) {
	srv := newTestServer(t, true)

	// Zero interval should be rejected and heartbeat should remain nil
	srv.StartHeartbeat(0)
	if srv.heartbeat != nil {
		t.Error("heartbeat should remain nil after invalid interval")
	}

	// Negative interval should also be rejected
	srv.StartHeartbeat(-1 * time.Second)
	if srv.heartbeat != nil {
		t.Error("heartbeat should remain nil after negative interval")
	}
}

func TestServer_StartHeartbeat_StartsHeartbeat(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	srv.StartHeartbeat(10 * time.Millisecond)

	srv.mu.Lock()
	hb := srv.heartbeat
	srv.mu.Unlock()

	if hb == nil {
		t.Fatal("heartbeat should be set after StartHeartbeat")
	}
	if !hb.IsRunning() {
		t.Error("heartbeat should be running after StartHeartbeat")
	}
}

func TestServer_StartHeartbeat_InvokesHandlers(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	var slot0Called, slot1Called atomic.Int32
	srv.RegisterHeartbeatHandler(0, func(slot uint16) { slot0Called.Add(1) })
	srv.RegisterHeartbeatHandler(1, func(slot uint16) { slot1Called.Add(1) })

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(55 * time.Millisecond)
	srv.StopHeartbeat()

	if slot0Called.Load() < 3 {
		t.Errorf("expected slot 0 handler to be called at least 3 times, got %d", slot0Called.Load())
	}
	if slot1Called.Load() < 3 {
		t.Errorf("expected slot 1 handler to be called at least 3 times, got %d", slot1Called.Load())
	}
}

func TestServer_StartHeartbeat_HandlerReceivesCorrectSlot(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	var receivedSlots sync.Map
	srv.RegisterHeartbeatHandler(5, func(slot uint16) {
		receivedSlots.Store(slot, true)
	})
	srv.RegisterHeartbeatHandler(7, func(slot uint16) {
		receivedSlots.Store(slot, true)
	})

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(35 * time.Millisecond)
	srv.StopHeartbeat()

	if _, ok := receivedSlots.Load(uint16(5)); !ok {
		t.Error("slot 5 handler should have been called with slot 5")
	}
	if _, ok := receivedSlots.Load(uint16(7)); !ok {
		t.Error("slot 7 handler should have been called with slot 7")
	}
}

func TestServer_StartHeartbeat_ReplacesExisting(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	srv.StartHeartbeat(10 * time.Millisecond)

	srv.mu.Lock()
	first := srv.heartbeat
	srv.mu.Unlock()

	srv.StartHeartbeat(20 * time.Millisecond)

	srv.mu.Lock()
	second := srv.heartbeat
	srv.mu.Unlock()

	if second == first {
		t.Error("StartHeartbeat should replace the existing heartbeat with a new instance")
	}
	if !second.IsRunning() {
		t.Error("new heartbeat should be running")
	}
	if first.IsRunning() {
		t.Error("old heartbeat should have been stopped")
	}
}

func TestServer_StartHeartbeat_InvalidIntervalPreservesExisting(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	srv.StartHeartbeat(10 * time.Millisecond)

	srv.mu.Lock()
	original := srv.heartbeat
	srv.mu.Unlock()

	// Invalid interval should not replace the running heartbeat
	srv.StartHeartbeat(0)

	srv.mu.Lock()
	current := srv.heartbeat
	srv.mu.Unlock()

	if current != original {
		t.Error("invalid interval should not replace the existing heartbeat")
	}
	if !current.IsRunning() {
		t.Error("existing heartbeat should still be running")
	}
}

func TestServer_StartHeartbeat_HandlerPanicRecovered(t *testing.T) {
	srv := newTestServer(t, true)
	defer srv.StopHeartbeat()

	var afterPanic atomic.Int32
	srv.RegisterHeartbeatHandler(0, func(slot uint16) {
		afterPanic.Add(1)
		panic("test panic in heartbeat handler")
	})

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(55 * time.Millisecond)
	srv.StopHeartbeat()

	// Handler should have been called multiple times; panics should be recovered
	if afterPanic.Load() < 2 {
		t.Errorf("expected multiple calls despite panics, got %d", afterPanic.Load())
	}
}

func TestServer_StopHeartbeat_WhenRunning(t *testing.T) {
	srv := newTestServer(t, true)

	srv.StartHeartbeat(10 * time.Millisecond)

	srv.mu.Lock()
	hb := srv.heartbeat
	srv.mu.Unlock()

	srv.StopHeartbeat()

	srv.mu.Lock()
	current := srv.heartbeat
	srv.mu.Unlock()

	if current != nil {
		t.Error("heartbeat field should be nil after StopHeartbeat")
	}
	if hb.IsRunning() {
		t.Error("heartbeat should not be running after StopHeartbeat")
	}
}

func TestServer_StopHeartbeat_WhenNotRunning(t *testing.T) {
	srv := newTestServer(t, true)

	// Should not panic or error when no heartbeat is running
	srv.StopHeartbeat()

	srv.mu.Lock()
	hb := srv.heartbeat
	srv.mu.Unlock()

	if hb != nil {
		t.Error("heartbeat should remain nil")
	}
}

func TestServer_StopHeartbeat_NoTicksAfterStop(t *testing.T) {
	srv := newTestServer(t, true)

	var tickCount atomic.Int32
	srv.RegisterHeartbeatHandler(0, func(slot uint16) { tickCount.Add(1) })

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(35 * time.Millisecond)
	srv.StopHeartbeat()

	countAtStop := tickCount.Load()
	time.Sleep(30 * time.Millisecond)

	if tickCount.Load() != countAtStop {
		t.Errorf("ticks continued after StopHeartbeat: %d vs %d", countAtStop, tickCount.Load())
	}
}

func TestServer_StartHeartbeat_RestartAfterStop(t *testing.T) {
	srv := newTestServer(t, true)

	var tickCount atomic.Int32
	srv.RegisterHeartbeatHandler(0, func(slot uint16) { tickCount.Add(1) })

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(25 * time.Millisecond)
	srv.StopHeartbeat()

	tickCount.Store(0)

	srv.StartHeartbeat(10 * time.Millisecond)
	time.Sleep(35 * time.Millisecond)
	srv.StopHeartbeat()

	if tickCount.Load() < 2 {
		t.Errorf("expected ticks after restart, got %d", tickCount.Load())
	}
}

func TestServer_RegisterLanguagePackHandlers(t *testing.T) {
	t.Run("get", func(t *testing.T) {
		srv := newTestServer(t, true)

		handlerCalled := false
		srv.RegisterReadLanguagePackHandler(0, func(ctx HandlerContext, req ReadLanguagePackRequest) (LanguagePack, StatusResult) {
			handlerCalled = true
			if req.Language != "es" {
				t.Errorf("expected language 'es', got %s", req.Language)
			}
			return NewLanguagePack().WithName("Spanish"), StatusResult{Code: StatusCodeOk}
		})

		lp, status := srv.InvokeReadLanguagePackHandler(validTestTransportContext(nil), ReadLanguagePackRequest{Slot: 0, Language: "es"})

		if !handlerCalled {
			t.Error("registered handler was not called")
		}
		if status.Code != StatusCodeOk {
			t.Errorf("expected OK status, got %v", status.Code)
		}
		if lp.GetName() != "Spanish" {
			t.Errorf("expected Spanish, got %q", lp.GetName())
		}
	})

	t.Run("create", func(t *testing.T) {
		srv := newTestServer(t, true)

		handlerCalled := false
		srv.RegisterCreateLanguagePackHandler(0, func(ctx HandlerContext, req CreateLanguagePackRequest) StatusResult {
			handlerCalled = true
			if req.Language != "fr" {
				t.Errorf("expected language 'fr', got %s", req.Language)
			}
			return StatusResult{Code: StatusCodeOk}
		})

		status := srv.InvokeCreateLanguagePackHandler(admTestTransportContext(t), CreateLanguagePackRequest{Slot: 0, Language: "fr", LanguagePack: NewLanguagePack()})

		if !handlerCalled {
			t.Error("registered handler was not called")
		}
		if status.Code != StatusCodeOk {
			t.Errorf("expected OK status, got %v", status.Code)
		}
	})

	t.Run("update", func(t *testing.T) {
		srv := newTestServer(t, true)

		handlerCalled := false
		srv.RegisterUpdateLanguagePackHandler(0, func(ctx HandlerContext, req UpdateLanguagePackRequest) StatusResult {
			handlerCalled = true
			return StatusResult{Code: StatusCodeOk}
		})

		status := srv.InvokeUpdateLanguagePackHandler(admTestTransportContext(t), UpdateLanguagePackRequest{Slot: 0, Language: "fr", LanguagePack: NewLanguagePack()})

		if !handlerCalled {
			t.Error("registered handler was not called")
		}
		if status.Code != StatusCodeOk {
			t.Errorf("expected OK status, got %v", status.Code)
		}
	})

	t.Run("delete", func(t *testing.T) {
		srv := newTestServer(t, true)

		handlerCalled := false
		srv.RegisterDeleteLanguagePackHandler(0, func(ctx HandlerContext, req DeleteLanguagePackRequest) StatusResult {
			handlerCalled = true
			return StatusResult{Code: StatusCodeOk}
		})

		status := srv.InvokeDeleteLanguagePackHandler(admTestTransportContext(t), DeleteLanguagePackRequest{Slot: 0, Language: "fr"})

		if !handlerCalled {
			t.Error("registered handler was not called")
		}
		if status.Code != StatusCodeOk {
			t.Errorf("expected OK status, got %v", status.Code)
		}
	})
}

func TestServer_LanguageHandlersNotRegistered(t *testing.T) {
	// validTestTransportContext carries the op write scope, enough to pass the
	// coarse read/write gate so each invoke reaches the missing-handler lookup.
	ctx := validTestTransportContext(nil)

	t.Run("get", func(t *testing.T) {
		srv := newTestServer(t, true)
		if _, status := srv.InvokeReadLanguagePackHandler(ctx, ReadLanguagePackRequest{Slot: 0, Language: "es"}); status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})

	t.Run("create", func(t *testing.T) {
		srv := newTestServer(t, true)
		if status := srv.InvokeCreateLanguagePackHandler(ctx, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})

	t.Run("update", func(t *testing.T) {
		srv := newTestServer(t, true)
		if status := srv.InvokeUpdateLanguagePackHandler(ctx, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})

	t.Run("delete", func(t *testing.T) {
		srv := newTestServer(t, true)
		if status := srv.InvokeDeleteLanguagePackHandler(ctx, DeleteLanguagePackRequest{Slot: 0, Language: "es"}); status.Code != StatusCodeNotFound {
			t.Errorf("expected NotFound, got %v", status.Code)
		}
	})
}

func TestServer_LanguageHandlersPermissionDenied(t *testing.T) {
	// "read write all" contains no recognized catena scopes, so it grants
	// neither read nor write. "st2138:cfg" grants read but not write.
	noReadContext := TransportContext{AccessToken: validTestJWTWithoutExecuteCommandScope}
	noWriteContext := TransportContext{AccessToken: validTestJWTWithCfgScope}

	t.Run("get requires read scope", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterReadLanguagePackHandler(0, func(ctx HandlerContext, req ReadLanguagePackRequest) (LanguagePack, StatusResult) {
			t.Fatal("handler should not run without read scope")
			return LanguagePack{}, StatusResult{Code: StatusCodeOk}
		})
		if _, status := srv.InvokeReadLanguagePackHandler(noReadContext, ReadLanguagePackRequest{Slot: 0, Language: "es"}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	t.Run("add requires write scope", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterCreateLanguagePackHandler(0, func(ctx HandlerContext, req CreateLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without write scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeCreateLanguagePackHandler(noWriteContext, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	t.Run("update requires write scope", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterUpdateLanguagePackHandler(0, func(ctx HandlerContext, req UpdateLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without write scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeUpdateLanguagePackHandler(noWriteContext, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	t.Run("delete requires write scope", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterDeleteLanguagePackHandler(0, func(ctx HandlerContext, req DeleteLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without write scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeDeleteLanguagePackHandler(noWriteContext, DeleteLanguagePackRequest{Slot: 0, Language: "es"}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	// validTestTransportContext carries the op write scope: enough to pass the
	// coarse write gate, but the spec requires adm specifically for mutations.
	opWriteContext := validTestTransportContext(nil)

	t.Run("add requires adm scope, not just write", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterCreateLanguagePackHandler(0, func(ctx HandlerContext, req CreateLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without adm scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeCreateLanguagePackHandler(opWriteContext, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	t.Run("update requires adm scope, not just write", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterUpdateLanguagePackHandler(0, func(ctx HandlerContext, req UpdateLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without adm scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeUpdateLanguagePackHandler(opWriteContext, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: NewLanguagePack()}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})

	t.Run("delete requires adm scope, not just write", func(t *testing.T) {
		srv := newTestServer(t, true)
		srv.RegisterDeleteLanguagePackHandler(0, func(ctx HandlerContext, req DeleteLanguagePackRequest) StatusResult {
			t.Fatal("handler should not run without adm scope")
			return StatusResult{Code: StatusCodeOk}
		})
		if status := srv.InvokeDeleteLanguagePackHandler(opWriteContext, DeleteLanguagePackRequest{Slot: 0, Language: "es"}); status.Code != StatusCodePermissionDenied {
			t.Errorf("expected PermissionDenied, got %v", status.Code)
		}
	})
}

// TestServer_LanguageHandlersValidation covers the request validation that the
// server owns so transports don't each repeat it: a language is always
// required, and create/update also require a non-nil pack.
func TestServer_LanguageHandlersValidation(t *testing.T) {
	srv := newTestServer(t, true)
	ctx := admTestTransportContext(t)

	// Register handlers so the invoke callback - where argument validation now
	// lives, after the auth/scope gate - is actually reached. The handlers must
	// never run, since every case below fails validation first.
	srv.RegisterReadLanguagePackHandler(0, func(HandlerContext, ReadLanguagePackRequest) (LanguagePack, StatusResult) {
		t.Fatal("handler should not run when validation fails")
		return LanguagePack{}, StatusResult{Code: StatusCodeOk}
	})
	srv.RegisterCreateLanguagePackHandler(0, func(HandlerContext, CreateLanguagePackRequest) StatusResult {
		t.Fatal("handler should not run when validation fails")
		return StatusResult{Code: StatusCodeOk}
	})
	srv.RegisterUpdateLanguagePackHandler(0, func(HandlerContext, UpdateLanguagePackRequest) StatusResult {
		t.Fatal("handler should not run when validation fails")
		return StatusResult{Code: StatusCodeOk}
	})
	srv.RegisterDeleteLanguagePackHandler(0, func(HandlerContext, DeleteLanguagePackRequest) StatusResult {
		t.Fatal("handler should not run when validation fails")
		return StatusResult{Code: StatusCodeOk}
	})

	t.Run("get requires language", func(t *testing.T) {
		if _, status := srv.InvokeReadLanguagePackHandler(ctx, ReadLanguagePackRequest{Slot: 0, Language: ""}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})

	t.Run("add requires language", func(t *testing.T) {
		if status := srv.InvokeCreateLanguagePackHandler(ctx, CreateLanguagePackRequest{Slot: 0, Language: "", LanguagePack: NewLanguagePack()}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})

	t.Run("add requires pack", func(t *testing.T) {
		if status := srv.InvokeCreateLanguagePackHandler(ctx, CreateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: LanguagePack{}}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})

	t.Run("update requires language", func(t *testing.T) {
		if status := srv.InvokeUpdateLanguagePackHandler(ctx, UpdateLanguagePackRequest{Slot: 0, Language: "", LanguagePack: NewLanguagePack()}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})

	t.Run("update requires pack", func(t *testing.T) {
		if status := srv.InvokeUpdateLanguagePackHandler(ctx, UpdateLanguagePackRequest{Slot: 0, Language: "es", LanguagePack: LanguagePack{}}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})

	t.Run("delete requires language", func(t *testing.T) {
		if status := srv.InvokeDeleteLanguagePackHandler(ctx, DeleteLanguagePackRequest{Slot: 0, Language: ""}); status.Code != StatusCodeInvalidArgument {
			t.Errorf("expected InvalidArgument, got %v", status.Code)
		}
	})
}

func TestServer_ResolveHandlerContext_RequestTimes(t *testing.T) {
	const startMillis = int64(1700000000123)

	tests := []struct {
		name        string
		metadata    map[string][]string
		wantPresent bool
		wantStart   time.Time
	}{
		{name: "absent", metadata: map[string][]string{"Other": {"x"}}},
		{name: "nil metadata", metadata: nil},
		{name: "valid", metadata: map[string][]string{"Request-Start": {"1700000000123"}}, wantPresent: true, wantStart: time.UnixMilli(startMillis)},
		{name: "zero is present", metadata: map[string][]string{"Request-Start": {"0"}}, wantPresent: true, wantStart: time.UnixMilli(0)},
		{name: "lowercase gRPC key", metadata: map[string][]string{"request-start": {"1700000000123"}}, wantPresent: true, wantStart: time.UnixMilli(startMillis)},
		{name: "multiple values uses first", metadata: map[string][]string{"Request-Start": {"1700000000123", "5"}}, wantPresent: true, wantStart: time.UnixMilli(startMillis)},
		{name: "empty values", metadata: map[string][]string{"Request-Start": {}}},
		{name: "invalid non-numeric", metadata: map[string][]string{"Request-Start": {"abc"}}},
		{name: "invalid negative", metadata: map[string][]string{"Request-Start": {"-5"}}},
		{name: "invalid overflow", metadata: map[string][]string{"Request-Start": {"9223372036854775808"}}},
	}

	for _, authzEnabled := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("authz=%v/%s", authzEnabled, tt.name), func(t *testing.T) {
				srv := newTestServer(t, authzEnabled)

				// Record before and after resolve times to compare and validate RequestReceived.
				before := time.Now()
				ctx, status := srv.resolveHandlerContext(validTestTransportContext(tt.metadata))
				after := time.Now()
				if status.Code != StatusCodeOk {
					t.Fatalf("expected OK, got %v", status)
				}

				start, present := ctx.RequestStart()
				if present != tt.wantPresent {
					t.Fatalf("expected present=%v, got %v", tt.wantPresent, present)
				}
				// Valid request start times should be passed along and marked present.
				if tt.wantPresent && !start.Equal(tt.wantStart) {
					t.Errorf("expected start %v, got %v", tt.wantStart, start)
				}
				// Invalid or missing request start times should be marked absent and zeroed.
				if !tt.wantPresent && !start.IsZero() {
					t.Errorf("expected zero start when absent, got %v", start)
				}

				received := ctx.RequestReceived()
				if received.Before(before) || received.After(after) {
					t.Errorf("expected received time within [%v, %v], got %v", before, after, received)
				}

				// the raw metadata stays in the context
				if len(tt.metadata) != len(ctx.Metadata) {
					t.Errorf("expected metadata to be preserved, got %v", ctx.Metadata)
				}
			})
		}
	}
}

func TestServer_ResolveHandlerContext_MetadataKeysLowercased(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string][]string
		want     map[string][]string
	}{
		{
			name:     "REST-style keys become lowercase",
			metadata: map[string][]string{"Content-Type": {"application/json"}, "X-Test-Tenant": {"a"}},
			want:     map[string][]string{"content-type": {"application/json"}, "x-test-tenant": {"a"}},
		},
		{
			name:     "gRPC-style keys are unchanged",
			metadata: map[string][]string{"content-type": {"application/grpc"}, "x-test-tenant": {"a"}},
			want:     map[string][]string{"content-type": {"application/grpc"}, "x-test-tenant": {"a"}},
		},
		{
			// "Request-Start" sorts before "request-start", so its values come first.
			name:     "keys differing only in case are merged in sorted key order",
			metadata: map[string][]string{"request-start": {"3"}, "Request-Start": {"1", "2"}},
			want:     map[string][]string{"request-start": {"1", "2", "3"}},
		},
		{
			name:     "nil stays nil",
			metadata: nil,
			want:     nil,
		},
	}

	for _, authzEnabled := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("authz=%v/%s", authzEnabled, tt.name), func(t *testing.T) {
				srv := newTestServer(t, authzEnabled)
				ctx, status := srv.resolveHandlerContext(validTestTransportContext(tt.metadata))
				if status.Code != StatusCodeOk {
					t.Fatalf("expected OK, got %v", status)
				}
				if !reflect.DeepEqual(ctx.Metadata, tt.want) {
					t.Errorf("expected metadata %v, got %v", tt.want, ctx.Metadata)
				}
			})
		}
	}
}

func TestServer_ResolveHandlerContext_RequestStartFromEitherKeyStyle(t *testing.T) {
	want := time.UnixMilli(1700000000123)
	for _, key := range []string{"Request-Start", "request-start"} {
		for _, authzEnabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("authz=%v/%s", authzEnabled, key), func(t *testing.T) {
				srv := newTestServer(t, authzEnabled)
				ctx, status := srv.resolveHandlerContext(validTestTransportContext(map[string][]string{key: {"1700000000123"}}))
				if status.Code != StatusCodeOk {
					t.Fatalf("expected OK, got %v", status)
				}
				start, present := ctx.RequestStart()
				if !present || !start.Equal(want) {
					t.Errorf("expected present start %v, got %v (present=%v)", want, start, present)
				}
				if got, ok := ctx.MetadataValue("Request-Start"); !ok || got != "1700000000123" {
					t.Errorf("expected MetadataValue to find Request-Start, got %q (ok=%v)", got, ok)
				}
			})
		}
	}
}

// The handler's metadata must not alias the transport's map or slices.
func TestServer_ResolveHandlerContext_MetadataIsCopied(t *testing.T) {
	srv := newTestServer(t, false)
	values := []string{"a"}
	input := map[string][]string{"x-key": values}
	ctx, status := srv.resolveHandlerContext(TransportContext{Metadata: input})
	if status.Code != StatusCodeOk {
		t.Fatalf("expected OK, got %v", status)
	}
	values[0] = "mutated"
	input["x-other"] = []string{"b"}
	if got := ctx.Metadata["x-key"]; len(got) != 1 || got[0] != "a" {
		t.Errorf("expected handler metadata to be unaffected by mutation, got %v", got)
	}
	if _, ok := ctx.Metadata["x-other"]; ok {
		t.Errorf("expected handler metadata to be unaffected by new keys, got %v", ctx.Metadata)
	}
}

// A valid Request-Start never bypasses token validation.
func TestServer_ResolveHandlerContext_InvalidTokenStillRejected(t *testing.T) {
	srv := newTestServer(t, true)
	_, status := srv.resolveHandlerContext(TransportContext{
		AccessToken: "not-a-jwt",
		Metadata:    map[string][]string{"Request-Start": {"1700000000123"}},
	})
	if status.Code != StatusCodeUnauthenticated {
		t.Fatalf("expected UNAUTHENTICATED, got %v", status)
	}
}

func TestServer_InvalidRequestStart_LoggedAtDebug(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv, err := NewServer(ServerOptions{Logger: log})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	s := srv.(*server)
	if _, status := s.resolveHandlerContext(TransportContext{Metadata: map[string][]string{"Request-Start": {"abc"}}}); status.Code != StatusCodeOk {
		t.Fatalf("expected OK, got %v", status)
	}
	if !strings.Contains(buf.String(), `"level":"DEBUG"`) || !strings.Contains(buf.String(), "Request-Start") {
		t.Errorf("expected debug log for invalid Request-Start, got %q", buf.String())
	}

	buf.Reset()
	if _, status := s.resolveHandlerContext(TransportContext{}); status.Code != StatusCodeOk {
		t.Fatalf("expected OK, got %v", status)
	}
	if buf.Len() != 0 {
		t.Errorf("expected no log when metadata is absent, got %q", buf.String())
	}
}

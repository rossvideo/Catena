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
 * @brief Unit tests for gRPC server endpoints
 * @file grpc_transport_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Christian Twarog (christian.twarog@rossvideo.com)
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-14
 */

package grpc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rossvideo/catena/sdks/go/pkg/catena"
	"github.com/rossvideo/catena/sdks/go/pkg/config"
	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/protos/rpc"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
	"github.com/rossvideo/catena/sdks/go/pkg/transports/internal/transporttest"
)

const bufSize = 1024 * 1024

type testTransportConfig struct {
	port          uint16
	reflection    bool
	disableHealth bool
	isDev         bool
	startupDelay  time.Duration
	grpcOpts      *Options
}

type testTransportOption func(*testTransportConfig)

// testOptions returns DefaultOptions with the given port.
func testOptions(port int) Options {
	opts := DefaultOptions()
	opts.Port = port
	return opts
}

// withTestTransportOptions builds the transport from opts as-is, ignoring the
// port and reflection settings. Start from DefaultOptions().
func withTestTransportOptions(opts Options) testTransportOption {
	return func(cfg *testTransportConfig) {
		cfg.grpcOpts = &opts
	}
}
func withTestTransportHealthDisabled() testTransportOption {
	return func(cfg *testTransportConfig) {
		cfg.disableHealth = true
	}
}
func withTestTransportDevMode(isDev bool) testTransportOption {
	return func(cfg *testTransportConfig) {
		cfg.isDev = isDev
	}
}

func withTestTransportReflection(enabled bool) testTransportOption {
	return func(cfg *testTransportConfig) {
		cfg.reflection = enabled
	}
}

// setupTestTransport creates an in-memory gRPC test server using bufconn
func setupTestTransport(t *testing.T, slots []uint16, opts ...testTransportOption) (*Transport, *transporttest.StubServerRuntime, *bufconn.Listener, func()) {
	t.Helper()

	cfg := testTransportConfig{
		port:         1234,
		reflection:   false,
		isDev:        false,
		startupDelay: 10 * time.Millisecond,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	lis := bufconn.Listen(bufSize)

	grpcOpts := testOptions(int(cfg.port))
	grpcOpts.Reflection = cfg.reflection
	grpcOpts.DisableHealth = cfg.disableHealth
	if cfg.grpcOpts != nil {
		grpcOpts = *cfg.grpcOpts
	}

	transport := NewTransport(grpcOpts)
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.Dev = cfg.isDev
	runtime.Slots = slots
	transport.runtime = runtime

	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := transport.grpcServer.Serve(lis); err != nil {
			t.Logf("server stopped: %v", err)
		}
	}()

	// Give server a moment to start
	if cfg.startupDelay > 0 {
		time.Sleep(cfg.startupDelay)
	}

	cleanup := func() {
		// Use Stop() instead of GracefulStop() in tests to avoid hanging
		// GracefulStop() waits for active streams which causes deadlocks in tests
		transport.grpcServer.Stop()
		lis.Close()
		<-served
	}

	return transport, runtime, lis, cleanup
}

// dialTestServer creates a client connection to the test server
func dialTestServer(ctx context.Context, lis *bufconn.Listener) (*grpc.ClientConn, error) {
	return grpc.DialContext(ctx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
}

// assertGRPCError checks that an error has the expected gRPC status code
func assertGRPCError(t *testing.T, err error, expectedCode codes.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %v, got nil", expectedCode)
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", err)
	}
	if st.Code() != expectedCode {
		t.Errorf("expected code %v, got %v (message: %s)", expectedCode, st.Code(), st.Message())
	}
}

// =============================================================================
// Test: NewTransport
// =============================================================================

func TestTransport_New(t *testing.T) {
	transport := NewTransport(testOptions(1234))

	if transport == nil {
		t.Fatal("NewTransport returned nil")
	}
	if transport.catenaService == nil {
		t.Error("catenaService is nil")
	}
	if transport.grpcServer == nil {
		t.Error("grpcServer is nil")
	}
	if transport.port != 1234 {
		t.Errorf("expected port 1234, got %d", transport.port)
	}
	if transport.reflection != false {
		t.Errorf("expected reflection false, got %v", transport.reflection)
	}
}

func TestTransport_PropagatesTransportContext(t *testing.T) {
	const accessToken = "Bearer grpc-token"
	const tenant = "tenant-a"

	newContext := func() (context.Context, context.CancelFunc) {
		baseCtx, cancel := context.WithCancel(context.Background())
		ctx := metadata.NewOutgoingContext(baseCtx, metadata.Pairs(
			"authorization", accessToken,
			"x-test-tenant", tenant,
		))
		return ctx, cancel
	}
	assertContext := func(t *testing.T, ctx catena.TransportContext) {
		t.Helper()
		if ctx.AccessToken != accessToken {
			t.Errorf("expected access token %q, got %q", accessToken, ctx.AccessToken)
		}
		if got := ctx.Metadata["authorization"]; len(got) != 1 || got[0] != accessToken {
			t.Errorf("expected authorization metadata %q, got %v", accessToken, got)
		}
		if got := ctx.Metadata["x-test-tenant"]; len(got) != 1 || got[0] != tenant {
			t.Errorf("expected tenant metadata %q, got %v", tenant, got)
		}
		if ctx.Ctx == nil {
			t.Error("expected the request context to be propagated, got nil")
		}
	}

	tests := []struct {
		name  string
		setup func(t *testing.T, runtime *transporttest.StubServerRuntime)
		run   func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc)
	}{
		{
			name: "get populated slots",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.GetSlotsFn = func(ctx catena.TransportContext) ([]uint16, catena.StatusResult) {
					assertContext(t, ctx)
					return []uint16{0}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc) {
				resp, err := makeGetPopulatedSlotsRequest(t, client, ctx)
				assertNoError(t, err)
				assertSlotList(t, resp, []uint32{0})
			},
		},
		{
			name: "get value",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
					assertContext(t, ctx)
					value, _ := st2138.ToValue(int32(42))
					return catena.Reply(value)
				}
			},
			run: func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc) {
				_, err := makeGetValueRequest(t, client, ctx, 0, "device.param1")
				assertNoError(t, err)
			},
		},
		{
			name: "multi set value",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
					assertContext(t, ctx)
					return catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc) {
				_, err := makeMultiSetValueRequest(t, client, ctx, 0, map[string]any{
					"param1": int32(1),
					"param2": "two",
				})
				assertNoError(t, err)
			},
		},
		{
			name: "device request",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
					assertContext(t, ctx)
					device, err := st2138.NewDevice(req.Slot).Build()
					if err != nil {
						t.Fatalf("expected no error for builder with valid value, got %v", err)
					}
					return []st2138.DeviceComponent{st2138.ComponentDevice(&device)}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc) {
				stream, err := makeDeviceRequest(t, client, ctx, 0)
				assertNoError(t, err)
				_ = receiveDeviceComponent(t, stream)
			},
		},
		{
			name: "connect",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				connection := transporttest.MakeTestConnection(1)
				runtime.RegisterTransportConnFn = func(transport catena.Transport, ctx catena.TransportContext) (*catena.Connection, catena.StatusResult) {
					assertContext(t, ctx)
					return connection, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
				runtime.DeregisterConnFn = func(connID int) {}
			},
			run: func(t *testing.T, client rpc.CatenaServiceClient, ctx context.Context, cancel context.CancelFunc) {
				stream, err := makeConnectRequest(t, client, ctx)
				assertNoError(t, err)
				cancel()
				_, _ = stream.Recv()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := newContext()
			defer cancel()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()
			tt.setup(t, runtime)

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()
			tt.run(t, client, ctx, cancel)
		})
	}
}

// =============================================================================
// Test: GetPopulatedSlots
// =============================================================================

func TestTransport_GetPopulatedSlots(t *testing.T) {
	tests := []struct {
		name          string
		slots         []uint16
		expectedSlots []uint32
	}{
		{
			name:          "single slot",
			slots:         []uint16{0},
			expectedSlots: []uint32{0},
		},
		{
			name:          "multiple slots",
			slots:         []uint16{0, 1, 2, 5},
			expectedSlots: []uint32{0, 1, 2, 5},
		},
		{
			name:          "empty slots",
			slots:         []uint16{},
			expectedSlots: []uint32{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, _, lis, cleanup := setupTestTransport(t, tt.slots)
			defer cleanup()

			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			resp, err := makeGetPopulatedSlotsRequest(t, client, ctx)
			assertNoError(t, err)
			assertSlotList(t, resp, tt.expectedSlots)
		})
	}
}

func TestTransport_GetPopulatedSlots_RuntimeError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{}, withTestTransportDevMode(true))
	defer cleanup()

	runtime.GetSlotsFn = func(ctx catena.TransportContext) ([]uint16, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodePermissionDenied, "no slot access")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeGetPopulatedSlotsRequest(t, client, ctx)
	if err == nil {
		t.Fatal("expected GetPopulatedSlots to return an error")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", err)
	}
	if st.Code() != codes.PermissionDenied {
		t.Errorf("expected PermissionDenied code, got %v", st.Code())
	}
	if st.Message() != "no slot access" {
		t.Errorf("expected propagated error message, got %q", st.Message())
	}
}

// =============================================================================
// Test: DeviceRequest
// =============================================================================

func TestTransport_DeviceRequest_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// Register mock handler
	handlerCalled := false
	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		handlerCalled = true
		device, err := st2138.NewDevice(req.Slot).
			WithDetailLevel(st2138.DetailLevelFull).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return []st2138.DeviceComponent{st2138.ComponentDevice(&device)}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeDeviceRequest(t, client, ctx, 0)
	assertNoError(t, err)

	msg := receiveDeviceComponent(t, stream)
	device := msg.GetDevice()
	assertDevice(t, device, 0)

	if !handlerCalled {
		t.Error("handler was not called")
	}

	// Verify stream is closed
	_, err = stream.Recv()
	if err != io.EOF {
		t.Errorf("expected EOF, got %v", err)
	}
}

func TestTransport_DeviceRequest_MultipleChunks(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// The handler streams the device in pieces: a skeleton Device chunk
	// followed by a param and a command component.
	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		brightness, err := st2138.NewParamInt32(50).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		reset, err := st2138.NewParamEmpty().Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		device, err := st2138.NewDevice(req.Slot).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return []st2138.DeviceComponent{
			st2138.ComponentDevice(&device),
			st2138.ComponentParam("brightness", &brightness),
			st2138.ComponentCommand("reset", &reset),
		}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeDeviceRequest(t, client, ctx, 0)
	assertNoError(t, err)

	first := receiveDeviceComponent(t, stream)
	assertDevice(t, first.GetDevice(), 0)

	second := receiveDeviceComponent(t, stream)
	if got := second.GetParam().GetOid(); got != "brightness" {
		t.Errorf("expected param chunk oid 'brightness', got %q", got)
	}

	third := receiveDeviceComponent(t, stream)
	if got := third.GetCommand().GetOid(); got != "reset" {
		t.Errorf("expected command chunk oid 'reset', got %q", got)
	}

	_, err = stream.Recv()
	if err != io.EOF {
		t.Errorf("expected EOF, got %v", err)
	}
}

func TestTransport_DeviceRequest_InvalidSlot(t *testing.T) {
	tests := []struct {
		name         string
		slot         uint32
		expectedCode codes.Code
	}{
		// only need to test out of bounds
		{
			name:         "slot exceeds uint16 max",
			slot:         70000,
			expectedCode: codes.InvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()

			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			stream, err := makeDeviceRequest(t, client, ctx, tt.slot)
			if err != nil {
				assertGRPCCode(t, err, tt.expectedCode, "expected error at stream creation")
				return
			}

			_, err = stream.Recv()
			assertGRPCCode(t, err, tt.expectedCode, "expected error at recv")
		})
	}
}

func TestTransport_DeviceRequest_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// Register handler that returns error
	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "device not found")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeDeviceRequest(t, client, ctx, 0)
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "handler error at stream creation")
		return
	}

	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.NotFound, "handler error at recv")
}

// =============================================================================
// Test: GetValue
// =============================================================================

func TestTransport_GetValue_Success(t *testing.T) {
	tests := []struct {
		name          string
		handlerValue  any
		validateValue func(*testing.T, *protos.Value)
	}{
		{
			name:         "int32 value",
			handlerValue: int32(42),
			validateValue: func(t *testing.T, v *protos.Value) {
				if v.GetInt32Value() != 42 {
					t.Errorf("expected 42, got %d", v.GetInt32Value())
				}
			},
		},
		{
			name:         "float32 value",
			handlerValue: float32(3.14),
			validateValue: func(t *testing.T, v *protos.Value) {
				if v.GetFloat32Value() != 3.14 {
					t.Errorf("expected 3.14, got %f", v.GetFloat32Value())
				}
			},
		},
		{
			name:         "string value",
			handlerValue: "hello",
			validateValue: func(t *testing.T, v *protos.Value) {
				if v.GetStringValue() != "hello" {
					t.Errorf("expected 'hello', got %s", v.GetStringValue())
				}
			},
		},
		{
			name:         "int32 array",
			handlerValue: []int32{1, 2, 3},
			validateValue: func(t *testing.T, v *protos.Value) {
				arr := v.GetInt32ArrayValues()
				if arr == nil {
					t.Fatal("expected int32 array, got nil")
				}
				if len(arr.Ints) != 3 {
					t.Errorf("expected 3 elements, got %d", len(arr.Ints))
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()

			runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
				if req.Fqoid != "device.param1" {
					t.Errorf("expected fqoid 'device.param1', got %s", req.Fqoid)
				}
				value, _ := st2138.ToValue(tt.handlerValue)
				return catena.Reply(value)
			}

			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			resp, err := makeGetValueRequest(t, client, ctx, 0, "device.param1")
			assertNoError(t, err)
			tt.validateValue(t, resp)
		})
	}
}

func TestTransport_GetValue_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeGetValueRequest(t, client, ctx, 999999, "device.param1")
	assertGRPCCode(t, err, codes.InvalidArgument, "") // Note: server returns NotFound for slots without handlers
}

func TestTransport_GetValue_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		return catena.ReplyError[st2138.Value](catena.StatusCodeNotFound, "param not supported")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeGetValueRequest(t, client, ctx, 0, "device.param1")
	assertGRPCCode(t, err, codes.NotFound, "handler error")
}

// =============================================================================
// Test: ListLanguages
// =============================================================================

func TestTransport_ListLanguages_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		handlerCalled = true
		if req.Slot != 0 {
			t.Errorf("expected slot 0, got %d", req.Slot)
		}
		return []string{"en", "fr", "es", "de"}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	resp, err := client.ListLanguages(ctx, &protos.Slot{Slot: 0})
	assertNoError(t, err)
	if !handlerCalled {
		t.Error("registered handler was not called")
	}

	expected := []string{"en", "fr", "es", "de"}
	if len(resp.GetLanguages()) != len(expected) {
		t.Fatalf("expected %d languages, got %d", len(expected), len(resp.GetLanguages()))
	}
	for i, lang := range expected {
		if resp.GetLanguages()[i] != lang {
			t.Errorf("language[%d]: expected %q, got %q", i, lang, resp.GetLanguages()[i])
		}
	}
}

func TestTransport_ListLanguages_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "no languages handler registered")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.ListLanguages(ctx, &protos.Slot{Slot: 0})
	assertGRPCCode(t, err, codes.NotFound, "handler error")
}

func TestTransport_ListLanguages_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		handlerCalled = true
		return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.ListLanguages(ctx, &protos.Slot{Slot: 999999})
	assertGRPCCode(t, err, codes.InvalidArgument, "invalid slot number")
	if handlerCalled {
		t.Error("handler should not be called when slot validation fails")
	}
}

// =============================================================================
// Test: GetParam
// =============================================================================

func TestTransport_GetParam_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		handlerCalled = true
		if req.Kind != st2138.ComponentKindParam || req.Fqoid != "counter" {
			t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
		}
		param, err := st2138.NewParamInt32(21).
			WithName(st2138.PolyglotText{"en": "Counter"}).
			WithMinimalSet(true).
			Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	resp, err := client.GetParam(ctx, &protos.GetParamPayload{Slot: 0, Oid: "counter"})
	assertNoError(t, err)

	if !handlerCalled {
		t.Error("handler was not called")
	}
	if resp.GetOid() != "counter" {
		t.Errorf("expected response oid 'counter', got %q", resp.GetOid())
	}
	param := resp.GetParam()
	if param == nil {
		t.Fatal("expected param, got nil")
	}
	if param.GetType() != protos.ParamType_INT32 {
		t.Errorf("expected type INT32, got %v", param.GetType())
	}
	if param.GetValue().GetInt32Value() != 21 {
		t.Errorf("expected value 21, got %d", param.GetValue().GetInt32Value())
	}
	if !param.GetMinimalSet() {
		t.Error("expected minimalSet=true")
	}
}

func TestTransport_GetParam_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.GetParam(ctx, &protos.GetParamPayload{Slot: 999999, Oid: "/counter"})
	assertGRPCCode(t, err, codes.InvalidArgument, "slot exceeds uint16 max")
}

func TestTransport_GetParam_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		if req.Kind != st2138.ComponentKindParam {
			t.Errorf("expected kind PARAM, got %v", req.Kind)
		}
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeNotFound, "param not found")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.GetParam(ctx, &protos.GetParamPayload{Slot: 0, Oid: "missing"})
	assertGRPCCode(t, err, codes.NotFound, "handler error")
}

func TestTransport_GetParam_NilComponent(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.GetParam(ctx, &protos.GetParamPayload{Slot: 0, Oid: "counter"})
	assertGRPCCode(t, err, codes.Internal, "nil param")
}

func TestTransport_GetComponent_Kinds(t *testing.T) {
	ctx := context.Background()

	param, err := st2138.NewParamInt32(42).Build()
	if err != nil {
		t.Fatalf("NewParamInt32(42).Build() failed: %v", err)
	}
	constraint, err := st2138.NewConstraintInt32Range(0, 100, 1).Build()
	if err != nil {
		t.Fatalf("NewConstraintInt32Range(0, 100, 1).Build() failed: %v", err)
	}
	menu, err := st2138.NewMenu().WithParamOids("brightness").Build()
	if err != nil {
		t.Fatalf("NewMenu().WithParamOids('brightness').Build() failed: %v", err)
	}
	command, err := st2138.NewParamEmpty().Build()
	if err != nil {
		t.Fatalf("NewParamEmpty().Build() failed: %v", err)
	}

	tests := []struct {
		kind    protos.GetComponentPayload_ComponentKind
		oid     string
		respond st2138.ComponentResponse
		check   func(t *testing.T, resp *protos.ComponentResponse)
	}{
		{
			kind: protos.GetComponentPayload_PARAM, oid: "brightness",
			respond: st2138.ComponentResponseParam("brightness", &param),
			check: func(t *testing.T, resp *protos.ComponentResponse) {
				if resp.GetParam().GetOid() != "brightness" || resp.GetParam().GetParam().GetValue().GetInt32Value() != 42 {
					t.Errorf("param response = %+v", resp.GetParam())
				}
			},
		},
		{
			kind: protos.GetComponentPayload_CONSTRAINT, oid: "range",
			respond: st2138.ComponentResponseConstraint("range", &constraint),
			check: func(t *testing.T, resp *protos.ComponentResponse) {
				if resp.GetSharedConstraint().GetOid() != "range" || resp.GetSharedConstraint().GetConstraint() == nil {
					t.Errorf("constraint response = %+v", resp.GetSharedConstraint())
				}
			},
		},
		{
			kind: protos.GetComponentPayload_MENU, oid: "status/main",
			respond: st2138.ComponentResponseMenu("status/main", &menu),
			check: func(t *testing.T, resp *protos.ComponentResponse) {
				if resp.GetMenu().GetOid() != "status/main" || resp.GetMenu().GetMenu() == nil {
					t.Errorf("menu response = %+v", resp.GetMenu())
				}
			},
		},
		{
			kind: protos.GetComponentPayload_COMMAND, oid: "reset",
			respond: st2138.ComponentResponseCommand("reset", &command),
			check: func(t *testing.T, resp *protos.ComponentResponse) {
				if resp.GetCommand().GetOid() != "reset" || resp.GetCommand().GetCommand() == nil {
					t.Errorf("command response = %+v", resp.GetCommand())
				}
			},
		},
		{
			kind: protos.GetComponentPayload_LANGUAGE_PACK, oid: "es",
			respond: st2138.ComponentResponseLanguagePack("es", "Spanish", map[string]string{"greeting": "Hola"}),
			check: func(t *testing.T, resp *protos.ComponentResponse) {
				pack := resp.GetLanguagePack()
				if pack.GetLanguage() != "es" || pack.GetLanguagePack().GetWords()["greeting"] != "Hola" {
					t.Errorf("language pack response = %+v", pack)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.kind.String(), func(t *testing.T) {
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()

			runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
				if req.Kind != st2138.ComponentKind(tt.kind) || req.Fqoid != tt.oid {
					t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
				}
				return tt.respond, catena.StatusWithCode(catena.StatusCodeOk, "")
			}

			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			resp, err := client.GetComponent(ctx, &protos.GetComponentPayload{Slot: 0, Oid: tt.oid, Kind: tt.kind})
			assertNoError(t, err)
			tt.check(t, resp)
		})
	}
}

func TestTransport_GetComponent_InvalidKind(t *testing.T) {
	ctx := context.Background()
	transport, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	srv, err := catena.NewServer(config.ServerOptions{})
	if err != nil {
		t.Fatalf("NewServer() failed: %v", err)
	}
	transport.runtime = srv.(catena.ServerRuntime)
	srv.RegisterGetComponentHandler(0, func(catena.HandlerContext, catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		t.Error("handler must not run")
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	})

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err = client.GetComponent(ctx, &protos.GetComponentPayload{Slot: 0, Oid: "brightness", Kind: protos.GetComponentPayload_UNUSED})
	assertGRPCCode(t, err, codes.InvalidArgument, "unused kind")
}

func TestTransport_GetComponent_NilResponse(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.GetComponent(ctx, &protos.GetComponentPayload{Slot: 0, Oid: "brightness", Kind: protos.GetComponentPayload_PARAM})
	assertGRPCCode(t, err, codes.Internal, "nil response")
}

// =============================================================================
// Test: SetValue
// =============================================================================

func TestTransport_SetValue_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	receivedValue := any(nil)
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		if len(req.Entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(req.Entries))
		}
		receivedValue = req.Entries[0].Value
		if req.Entries[0].Fqoid != "device.param1" {
			t.Errorf("expected fqoid 'device.param1', got %s", req.Entries[0].Fqoid)
		}
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeSetValueRequest(t, client, ctx, 0, "device.param1", int32(100))
	assertNoError(t, err)

	if receivedValue == nil {
		t.Fatal("handler did not receive value")
	}
	intVal, ok := receivedValue.(int32)
	if !ok {
		t.Errorf("expected int32, got %T", receivedValue)
	}
	if intVal != 100 {
		t.Errorf("expected 100, got %d", intVal)
	}
}

// Clients such as DashBoard send oids with a leading slash; the transport must
// strip it so handlers see the slash-free form the REST transport produces.
func TestTransport_SetValue_LeadingSlashNormalized(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		if len(req.Entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(req.Entries))
		}
		if req.Entries[0].Fqoid != "brightness" {
			t.Errorf("expected fqoid 'brightness', got %q", req.Entries[0].Fqoid)
		}
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeSetValueRequest(t, client, ctx, 0, "/brightness", int32(50))
	assertNoError(t, err)
}

func TestTransport_SetValue_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeSetValueRequest(t, client, ctx, 999999, "device.param1", int32(100))
	assertGRPCCode(t, err, codes.InvalidArgument, "")
}

func TestTransport_SetValue_NilValue(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.SetValue(ctx, &protos.SingleSetValuePayload{
		Slot:  0,
		Value: nil,
	})

	assertGRPCCode(t, err, codes.InvalidArgument, "nil value")
}

func TestTransport_SetValue_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeInvalidArgument, "value out of range")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeSetValueRequest(t, client, ctx, 0, "device.param1", int32(100))
	assertGRPCCode(t, err, codes.InvalidArgument, "handler error")
}

// =============================================================================
// Test: MultiSetValue
// =============================================================================

func TestTransport_MultiSetValue_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	callCount := 0
	var got []catena.SetValueEntry
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		callCount++
		got = req.Entries
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeMultiSetValueRequest(t, client, ctx, 0, map[string]any{
		"param1": int32(10),
		"param2": "test",
		"param3": float32(3.14),
	})
	assertNoError(t, err)

	if callCount != 1 {
		t.Errorf("expected handler to be called once, got %d", callCount)
	}
	if len(got) != 3 {
		t.Errorf("expected 3 entries delivered to handler, got %d", len(got))
	}
}

func TestTransport_MultiSetValue_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeMultiSetValueRequest(t, client, ctx, 999999, map[string]any{
		"param1": int32(10),
	})
	assertGRPCCode(t, err, codes.InvalidArgument, "")
}

func TestTransport_MultiSetValue_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	callCount := 0
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		callCount++
		return catena.StatusWithCode(catena.StatusCodeInvalidArgument, "value invalid")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := makeMultiSetValueRequest(t, client, ctx, 0, map[string]any{
		"param1": int32(10),
		"param2": "test",
		"param3": float32(3.14),
	})
	assertGRPCCode(t, err, codes.InvalidArgument, "handler error")

	if callCount != 1 {
		t.Errorf("expected handler called once, got %d", callCount)
	}
}

func TestTransport_MultiSetValue_EmptyValues(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	callCount := 0
	var got []catena.SetValueEntry
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		callCount++
		got = req.Entries
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	_, err := client.MultiSetValue(ctx, &protos.MultiSetValuePayload{
		Slot:   0,
		Values: []*protos.SetValuePayload{},
	})

	if err != nil {
		t.Fatalf("MultiSetValue with empty values failed: %v", err)
	}

	if callCount != 1 {
		t.Errorf("expected handler to be called once, got %d calls", callCount)
	}
	if len(got) != 0 {
		t.Errorf("expected 0 entries delivered to handler, got %d", len(got))
	}
}

// =============================================================================
// Test: ExternalObjectRequest
// =============================================================================

func TestTransport_ExternalObjectRequest_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		handlerCalled = true
		if req.Fqoid != "device.image1" {
			t.Errorf("expected fqoid 'device.image1', got %s", req.Fqoid)
		}
		payload := st2138.ToPayloadFromURL("http://example.com/asset.jpg")
		asset, _ := st2138.ToAsset(payload, true)
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExternalObjectRequest(t, client, ctx, 0, "device.image1")
	assertNoError(t, err)

	msg := receiveExternalObject(t, stream)
	assertExternalObject(t, msg, true)

	if !handlerCalled {
		t.Error("handler was not called")
	}

	// Verify stream is closed
	assertStreamEOF(t, stream)
}

func TestTransport_ExternalObjectRequest_MultipleChunks(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// The handler streams a large asset as several chunks whose payload bytes
	// the client concatenates in send order.
	chunks := [][]byte{[]byte("first-"), []byte("second-"), []byte("third")}
	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		assets := make([]st2138.Asset, 0, len(chunks))
		for _, data := range chunks {
			asset, _ := st2138.ToAsset(st2138.ToPayload(data, "application/octet-stream", "blob.bin"), false)
			assets = append(assets, asset)
		}
		return assets, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExternalObjectRequest(t, client, ctx, 0, "device.image1")
	assertNoError(t, err)

	var received []byte
	for range chunks {
		msg := receiveExternalObject(t, stream)
		received = append(received, msg.GetPayload().GetPayload()...)
	}
	if got, want := string(received), "first-second-third"; got != want {
		t.Errorf("concatenated payload = %q, want %q", got, want)
	}

	assertStreamEOF(t, stream)
}

func TestTransport_ExternalObjectRequest_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExternalObjectRequest(t, client, ctx, 999999, "device.image1")
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "NotFound for invalid slot at stream creation") // Note: server returns NotFound for slots without handlers
		return
	}

	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.InvalidArgument, "")
}

func TestTransport_ExternalObjectRequest_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "asset not found")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExternalObjectRequest(t, client, ctx, 0, "device.image1")
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "handler error at stream creation")
		return
	}

	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.NotFound, "handler error at recv")
}

// =============================================================================
// Test: ParamInfoRequest
// =============================================================================

func TestTransport_ParamInfoRequest_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
		handlerCalled = true
		if req.OidPrefix != "parent" {
			t.Errorf("expected oidPrefix 'parent', got %s", req.OidPrefix)
		}
		if !req.Recursive {
			t.Error("expected recursive=true")
		}
		parent := st2138.PolyglotText{"en": "Parent"}
		return []st2138.ParamInfo{
			st2138.NewParamInfo("parent", parent, st2138.ParamTypeStruct, "", 0),
			st2138.NewParamInfo("parent/child", nil, st2138.ParamTypeInt32, "", 0),
			st2138.NewParamInfo("parent/arr", nil, st2138.ParamTypeStringArray, "", 5),
		}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeParamInfoRequest(t, client, ctx, 0, "parent", true)
	assertNoError(t, err)

	count := 0
	var lastEntry *protos.ParamInfoResponse
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			break
		}
		assertNoError(t, err)
		count++
		lastEntry = msg
	}

	if count != 3 {
		t.Errorf("expected 3 entries, got %d", count)
	}
	if lastEntry == nil || lastEntry.GetInfo() == nil {
		t.Fatal("expected last entry to have populated Info")
	}
	if lastEntry.GetArrayLength() != 5 {
		t.Errorf("expected last entry array_length=5, got %d", lastEntry.GetArrayLength())
	}
	if !handlerCalled {
		t.Error("handler was not called")
	}
}

func TestTransport_ParamInfoRequest_TopLevel(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
		if req.OidPrefix != "" {
			t.Errorf("expected empty oidPrefix, got %q", req.OidPrefix)
		}
		if req.Recursive {
			t.Error("expected recursive=false")
		}
		return []st2138.ParamInfo{
			st2138.NewParamInfo("a", nil, st2138.ParamTypeInt32, "", 0),
			st2138.NewParamInfo("b", nil, st2138.ParamTypeFloat32, "", 0),
		}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeParamInfoRequest(t, client, ctx, 0, "", false)
	assertNoError(t, err)

	count := 0
	for {
		_, err := stream.Recv()
		if err == io.EOF {
			break
		}
		assertNoError(t, err)
		count++
	}
	if count != 2 {
		t.Errorf("expected 2 entries, got %d", count)
	}
}

func TestTransport_ParamInfoRequest_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "param not found")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeParamInfoRequest(t, client, ctx, 0, "missing", false)
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "handler error at stream creation")
		return
	}
	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.NotFound, "handler error at recv")
}

// TestTransport_ParamInfoRequest_EmptyResult_OK verifies that the gRPC
// transport treats an OK + empty result as a well-formed empty stream rather
// than inventing a NOT_FOUND. Handlers own NOT_FOUND for missing oids.
func TestTransport_ParamInfoRequest_EmptyResult_OK(t *testing.T) {
	t.Run("specific oid empty", func(t *testing.T) {
		ctx := context.Background()
		_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
		defer cleanup()

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		client, cleanup := setupGRPCClient(t, ctx, lis)
		defer cleanup()

		stream, err := makeParamInfoRequest(t, client, ctx, 0, "missing", false)
		assertNoError(t, err)

		count := 0
		for {
			_, err := stream.Recv()
			if err == io.EOF {
				break
			}
			assertNoError(t, err)
			count++
		}
		if count != 0 {
			t.Errorf("expected empty stream, got %d entries", count)
		}
	})

	t.Run("top-level empty", func(t *testing.T) {
		ctx := context.Background()
		_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
		defer cleanup()

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		client, cleanup := setupGRPCClient(t, ctx, lis)
		defer cleanup()

		stream, err := makeParamInfoRequest(t, client, ctx, 0, "", false)
		assertNoError(t, err)

		count := 0
		for {
			_, err := stream.Recv()
			if err == io.EOF {
				break
			}
			assertNoError(t, err)
			count++
		}
		if count != 0 {
			t.Errorf("expected empty stream, got %d entries", count)
		}
	})
}

func TestTransport_ParamInfoRequest_SlotExceedsMax(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeParamInfoRequest(t, client, ctx, 70000, "x", false)
	if err != nil {
		assertGRPCCode(t, err, codes.InvalidArgument, "slot exceeds uint16 max at stream creation")
		return
	}
	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.InvalidArgument, "slot exceeds uint16 max at recv")
}

// =============================================================================
// Test: ExecuteCommand
// =============================================================================

func TestTransport_ExecuteCommand_WithResponse(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	handlerCalled := false
	runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
		handlerCalled = true
		if req.CommandFqoid != "device.reboot" {
			t.Errorf("expected fqoid 'device.reboot', got %s", req.CommandFqoid)
		}
		if req.Payload == nil {
			t.Error("expected non-nil payload")
		}
		value, _ := st2138.ToValue(string("Command executed"))
		return []st2138.CommandResponse{st2138.CommandValue(value)}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExecuteCommandRequest(t, client, ctx, 0, "device.reboot", int32(5), true)
	assertNoError(t, err)

	resp := receiveCommandResponse(t, stream)
	assertCommandHasResponse(t, resp)
	assertStringValue(t, resp.GetResponse(), "Command executed")

	if !handlerCalled {
		t.Error("handler was not called")
	}

	// Verify stream is closed
	assertStreamEOF(t, stream)
}

func TestTransport_ExecuteCommand_WithoutResponse(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
		return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExecuteCommandRequest(t, client, ctx, 0, "device.command", nil, true)
	assertNoError(t, err)

	resp := receiveCommandResponse(t, stream)
	assertCommandNoResponse(t, resp)
}

func TestTransport_ExecuteCommand_NilPayload(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	receivedPayload := "not nil"
	runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
		if req.Payload != nil {
			receivedPayload = "not nil"
		} else {
			receivedPayload = "nil"
		}
		value, _ := st2138.ToValue(string("OK"))
		return []st2138.CommandResponse{st2138.CommandValue(value)}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExecuteCommandRequest(t, client, ctx, 0, "device.command", nil, true)
	assertNoError(t, err)

	_ = receiveCommandResponse(t, stream)

	if receivedPayload != "nil" {
		t.Errorf("expected handler to receive nil payload, got %s", receivedPayload)
	}
}

func TestTransport_ExecuteCommand_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExecuteCommandRequest(t, client, ctx, 999999, "device.command", nil, true)
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "NotFound for invalid slot at stream creation") // Note: server returns NotFound for slots without handlers
		return
	}

	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.InvalidArgument, "")
}

func TestTransport_ExecuteCommand_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "command not supported")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeExecuteCommandRequest(t, client, ctx, 0, "device.command", nil, true)
	if err != nil {
		assertGRPCCode(t, err, codes.NotFound, "handler error at stream creation")
		return
	}

	_, err = stream.Recv()
	assertGRPCCode(t, err, codes.NotFound, "handler error at recv")
}

// =============================================================================
// Test: Connect
// =============================================================================

func TestTransport_Connect_BroadcastUpdates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	stream, err := makeConnectRequest(t, client, ctx)
	assertNoError(t, err)

	// Broadcast an update
	go func() {
		time.Sleep(100 * time.Millisecond)
		connection.Updates <- &protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{
				Value: &protos.PushUpdates_PushValue{
					Oid: "device.param1",
					Value: &protos.Value{
						Kind: &protos.Value_Int32Value{
							Int32Value: 99,
						},
					},
				},
			},
		}
	}()

	// Receive broadcast update and verify
	msg := receivePushUpdate(t, stream)
	value := assertPushUpdateValue(t, msg, 0, "device.param1")
	assertInt32Value(t, value, 99)

	// Important: Cancel context to close stream before cleanup
	cancel()
}

func TestTransport_Connect_ClientDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.WithConnection(transporttest.MakeTestConnection(1))

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeConnectRequest(t, client, ctx)
	assertNoError(t, err)

	// Cancel context to simulate client disconnect
	cancel()

	// Next Recv should fail with Canceled error
	_, err = stream.Recv()
	if err == nil {
		t.Fatal("expected error after context cancellation")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", err)
	}
	if st.Code() != codes.Canceled {
		t.Errorf("expected Canceled code, got %v", st.Code())
	}
}

func TestTransport_Connect_Rejected(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// Register WithConnection handler that rejects connection
	runtime.RegisterTransportConnFn = func(transport catena.Transport, ctx catena.TransportContext) (*catena.Connection, catena.StatusResult) {
		return nil, catena.StatusResult{Code: catena.StatusCodeResourceExhausted, Error: "connection rejected"} // Reject connection
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeConnectRequest(t, client, ctx)
	if err != nil {
		t.Fatalf("Unexpected error making Connect request: %s", err)
	}
	_, err = stream.Recv()
	if err == nil {
		t.Fatal("expected error for rejected connection")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", err)
	}
	if st.Code() != codes.ResourceExhausted {
		t.Errorf("expected ResourceExhausted code, got %v", st.Code())
	}
}

func TestTransport_Connect_Shutdown(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	stream, err := makeConnectRequest(t, client, ctx)
	assertNoError(t, err)

	// Simulate server shutdown by sending the Done signal on the connection
	connection.Done <- struct{}{}

	// Next Recv should fail with Unavailable error
	_, err = stream.Recv()
	if err == nil {
		t.Fatal("expected error after server shutdown")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", err)
	}
	if st.Code() != codes.Unavailable {
		t.Errorf("expected Unavailable code, got %v", st.Code())
	}
}

func TestTransport_Connect_TokenExpired(t *testing.T) {
	ctx := context.Background()
	lis := bufconn.Listen(bufSize)
	opts := testOptions(1234)
	opts.DisableHealth = true
	transport := NewTransport(opts)

	// A real server owns the connection, so the queue records the expiry close.
	built, err := catena.NewServer(catena.ServerOptions{
		AuthzEnabled: true,
		JwtOptions: catena.JwtValidationOptions{
			InsecureSkipSignatureValidation: true,
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	runtime, ok := built.(catena.ServerRuntime)
	if !ok {
		t.Fatal("server does not implement ServerRuntime")
	}
	transport.runtime = runtime
	t.Cleanup(func() { built.Shutdown(context.Background()) })

	served := make(chan struct{})
	go func() {
		defer close(served)
		if err := transport.grpcServer.Serve(lis); err != nil {
			t.Logf("server stopped: %v", err)
		}
	}()
	t.Cleanup(func() {
		transport.grpcServer.Stop()
		lis.Close()
		<-served
	})
	time.Sleep(10 * time.Millisecond)

	exp := time.Now().Add(2 * time.Second)
	token := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub":   "test-user",
		"azp":   "test-client",
		"scope": st2138.ScopeMon,
		"exp":   exp.Unix(),
	})
	signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	client, cleanupClient := setupGRPCClient(t, ctx, lis)
	t.Cleanup(cleanupClient)

	streamCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", signed))
	stream, err := makeConnectRequest(t, client, streamCtx)
	assertNoError(t, err)

	errCh := make(chan error, 1)
	go func() {
		for {
			_, recvErr := stream.Recv()
			if recvErr != nil {
				errCh <- recvErr
				return
			}
		}
	}()

	var recvErr error
	select {
	case recvErr = <-errCh:
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for the connection to expire")
	}

	st, ok := status.FromError(recvErr)
	if !ok {
		t.Fatalf("expected gRPC status error, got %v", recvErr)
	}
	if st.Code() != codes.Unauthenticated {
		t.Errorf("expected Unauthenticated code, got %v", st.Code())
	}
	if st.Message() != "JWS token expired" {
		t.Errorf("expected message %q, got %q", "JWS token expired", st.Message())
	}
}

// =============================================================================
// Test: Error Messages Dev vs Prod
// =============================================================================

func TestTransport_ErrorMessages_DevVsProd(t *testing.T) {
	type endpoint struct {
		name          string
		devMessage    string
		grpcCode      codes.Code
		setupHandlers func(*transporttest.StubServerRuntime)
		callEndpoint  func(rpc.CatenaServiceClient, context.Context) error
	}

	endpoints := []endpoint{
		{
			name:       "GetValue",
			devMessage: "param not supported",
			grpcCode:   codes.Unimplemented,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
					return catena.ReplyError[st2138.Value](catena.StatusCodeUnimplemented, "param not supported")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.GetValue(ctx, &protos.GetValuePayload{Slot: 0, Oid: "device.param1"})
				return err
			},
		},
		{
			name:       "SetValue",
			devMessage: "value out of range",
			grpcCode:   codes.InvalidArgument,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
					return catena.StatusWithCode(catena.StatusCodeInvalidArgument, "value out of range")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				protoValue, _ := st2138.ToProto(int32(100))
				_, err := client.SetValue(ctx, &protos.SingleSetValuePayload{
					Slot: 0,
					Value: &protos.SetValuePayload{
						Oid:   "device.param1",
						Value: protoValue,
					},
				})
				return err
			},
		},
		{
			name:       "MultiSetValue",
			devMessage: "multi set failed",
			grpcCode:   codes.FailedPrecondition,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
					return catena.StatusWithCode(catena.StatusCodeFailedPrecondition, "multi set failed")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				protoValue, _ := st2138.ToProto(int32(1))
				_, err := client.MultiSetValue(ctx, &protos.MultiSetValuePayload{
					Slot: 0,
					Values: []*protos.SetValuePayload{
						{Oid: "device.param1", Value: protoValue},
					},
				})
				return err
			},
		},
		{
			name:       "AddLanguage",
			devMessage: "language not writable",
			grpcCode:   codes.PermissionDenied,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
					return catena.StatusWithCode(catena.StatusCodePermissionDenied, "language not writable")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.AddLanguage(ctx, &protos.AddLanguagePayload{
					Slot:     0,
					Language: "nl",
					LanguagePack: &protos.LanguagePack{
						Name:  "Global Dutch",
						Words: map[string]string{"greeting": "Hallo"},
					},
				})
				return err
			},
		},
		{
			name:       "LanguagePackRequest",
			devMessage: "language not found",
			grpcCode:   codes.NotFound,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
					return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeNotFound, "language not found")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.LanguagePackRequest(ctx, &protos.LanguagePackRequestPayload{Slot: 0, Language: "nl"})
				return err
			},
		},
		{
			name:       "RefreshToken",
			devMessage: "invalid access token",
			grpcCode:   codes.Unauthenticated,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.RefreshTokenFn = func(ctx catena.TransportContext, reason string) (catena.RefreshTokenResult, catena.StatusResult) {
					return catena.RefreshTokenResult{}, catena.StatusWithCode(catena.StatusCodeUnauthenticated, "invalid access token")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.RefreshToken(ctx, &protos.RefreshTokenPayload{Reason: "test"})
				return err
			},
		},
		{
			name:       "RevokeAccess",
			devMessage: "RevokeAccess not implemented",
			grpcCode:   codes.Unimplemented,
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.RevokeAccess(ctx, &protos.RevokeAccessPayload{Subject: "test-subject"})
				return err
			},
		},
	}

	for _, ep := range endpoints {
		ep := ep
		t.Run(ep.name+"/dev_shows_details", func(t *testing.T) {
			ctx := context.Background()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportDevMode(true))
			defer cleanup()

			if ep.setupHandlers != nil {
				ep.setupHandlers(runtime)
			}

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()

			err := ep.callEndpoint(client, ctx)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			st, ok := status.FromError(err)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", err)
			}
			if st.Message() != ep.devMessage {
				t.Errorf("expected message %q, got %q", ep.devMessage, st.Message())
			}
		})

		t.Run(ep.name+"/prod_hides_details", func(t *testing.T) {
			ctx := context.Background()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportDevMode(false))
			defer cleanup()

			if ep.setupHandlers != nil {
				ep.setupHandlers(runtime)
			}

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()

			err := ep.callEndpoint(client, ctx)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			st, ok := status.FromError(err)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", err)
			}
			expectedMessage := ep.grpcCode.String()
			if st.Message() != expectedMessage {
				t.Errorf("expected message %q, got %q", expectedMessage, st.Message())
			}
		})
	}
}

func TestErrorMessages_DevVsProd_Streaming(t *testing.T) {
	type endpoint struct {
		name          string
		devMessage    string
		grpcCode      codes.Code
		setupHandlers func(*transporttest.StubServerRuntime)
		callEndpoint  func(rpc.CatenaServiceClient, context.Context) error
	}

	endpoints := []endpoint{
		{
			name:       "DeviceRequest",
			devMessage: "device not found",
			grpcCode:   codes.NotFound,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
					return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "device not found")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.DeviceRequest(ctx, &protos.DeviceRequestPayload{Slot: 0})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
		{
			name:       "ExternalObjectRequest",
			devMessage: "asset not found",
			grpcCode:   codes.NotFound,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
					return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "asset not found")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.ExternalObjectRequest(ctx, &protos.ExternalObjectRequestPayload{Slot: 0, Oid: "device.image1"})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
		{
			name:       "ExecuteCommand",
			devMessage: "command not supported",
			grpcCode:   codes.Unimplemented,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
					return nil, catena.StatusWithCode(catena.StatusCodeUnimplemented, "command not supported")
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.ExecuteCommand(ctx, &protos.ExecuteCommandPayload{Slot: 0, Oid: "device.command"})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
		{
			name:       "ParamInfoRequest",
			devMessage: "param not found",
			grpcCode:   codes.NotFound,
			setupHandlers: func(runtime *transporttest.StubServerRuntime) {
				runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
					return nil, catena.StatusResult{Code: catena.StatusCodeNotFound, Error: "param not found"}
				}
			},
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.ParamInfoRequest(ctx, &protos.ParamInfoRequestPayload{Slot: 0, OidPrefix: "device"})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
		{
			name:       "UpdateSubscriptions",
			devMessage: "UpdateSubscriptions not implemented",
			grpcCode:   codes.Unimplemented,
			callEndpoint: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.UpdateSubscriptions(ctx, &protos.UpdateSubscriptionsPayload{Slot: 0})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
	}

	for _, ep := range endpoints {
		ep := ep
		t.Run(ep.name+"/dev_shows_details", func(t *testing.T) {
			ctx := context.Background()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportDevMode(true))
			defer cleanup()

			if ep.setupHandlers != nil {
				ep.setupHandlers(runtime)
			}

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()

			err := ep.callEndpoint(client, ctx)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			st, ok := status.FromError(err)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", err)
			}
			if st.Message() != ep.devMessage {
				t.Errorf("expected message %q, got %q", ep.devMessage, st.Message())
			}
		})

		t.Run(ep.name+"/prod_hides_details", func(t *testing.T) {
			ctx := context.Background()
			_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportDevMode(false))
			defer cleanup()

			if ep.setupHandlers != nil {
				ep.setupHandlers(runtime)
			}

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()

			err := ep.callEndpoint(client, ctx)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			st, ok := status.FromError(err)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", err)
			}
			expectedMessage := ep.grpcCode.String()
			if st.Message() != expectedMessage {
				t.Errorf("expected message %q, got %q", expectedMessage, st.Message())
			}
		})
	}
}

// =============================================================================
// Test: Unimplemented Endpoints
// =============================================================================

func TestTransport_UnimplementedEndpoints(t *testing.T) {
	tests := []struct {
		name     string
		callFunc func(rpc.CatenaServiceClient, context.Context) error
	}{
		{
			name: "UpdateSubscriptions",
			callFunc: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				stream, err := client.UpdateSubscriptions(ctx, &protos.UpdateSubscriptionsPayload{
					Slot: 0,
				})
				if err != nil {
					return err
				}
				_, err = stream.Recv()
				return err
			},
		},
		{
			name: "RevokeAccess",
			callFunc: func(client rpc.CatenaServiceClient, ctx context.Context) error {
				_, err := client.RevokeAccess(ctx, &protos.RevokeAccessPayload{
					Subject: "test-subject",
				})
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()

			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			err := tt.callFunc(client, ctx)
			assertGRPCCode(t, err, codes.Unimplemented, "unimplemented endpoint")
		})
	}
}

// =============================================================================
// Test: RefreshToken
// =============================================================================

func TestTransport_RefreshToken(t *testing.T) {
	const accessToken = "Bearer refresh-token"

	// call sets up a transport whose runtime RefreshToken is fn, then invokes
	// the RPC with the access token in the outgoing metadata.
	call := func(t *testing.T, fn func(catena.TransportContext, string) (catena.RefreshTokenResult, catena.StatusResult), reason string) (*protos.ConnectionStatus, error) {
		t.Helper()

		ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", accessToken))
		_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
		runtime.RefreshTokenFn = fn
		client, clientCleanup := setupGRPCClient(t, ctx, lis)

		t.Cleanup(cleanup)
		t.Cleanup(clientCleanup)
		return client.RefreshToken(ctx, &protos.RefreshTokenPayload{Reason: reason})
	}

	// startWithServer serves the transport over bufconn with a real catena
	// server behind it instead of the stub runtime, and returns a client for it.
	startWithServer := func(t *testing.T, serverOpts catena.ServerOptions) (catena.Server, rpc.CatenaServiceClient) {
		t.Helper()

		lis := bufconn.Listen(bufSize)
		opts := testOptions(1234)
		opts.DisableHealth = true
		transport := NewTransport(opts)

		server, err := catena.NewServer(serverOpts)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}

		runtime, ok := server.(catena.ServerRuntime)
		if !ok {
			t.Fatal("server does not implement ServerRuntime")
		}
		transport.runtime = runtime
		t.Cleanup(func() { server.Shutdown(context.Background()) })

		go func() {
			if err := transport.grpcServer.Serve(lis); err != nil {
				t.Logf("server stopped: %v", err)
			}
		}()
		t.Cleanup(func() {
			transport.grpcServer.Stop()
			lis.Close()
		})
		time.Sleep(10 * time.Millisecond)

		client, clientCleanup := setupGRPCClient(t, context.Background(), lis)
		t.Cleanup(clientCleanup)

		return server, client
	}

	t.Run("success passes token and reason and maps result", func(t *testing.T) {
		var gotToken, gotReason string
		resp, err := call(t, func(ctx catena.TransportContext, reason string) (catena.RefreshTokenResult, catena.StatusResult) {
			gotToken = ctx.AccessToken
			gotReason = reason
			return catena.RefreshTokenResult{Connected: true, Expiry: 12345}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}, "token about to expire")

		assertNoError(t, err)

		if gotToken != accessToken {
			t.Errorf("expected access token %q, got %q", accessToken, gotToken)
		}
		if gotReason != "token about to expire" {
			t.Errorf("expected reason %q, got %q", "token about to expire", gotReason)
		}
		if !resp.GetConnected() {
			t.Error("expected connected true")
		}
		if resp.GetExp() != 12345 {
			t.Errorf("expected exp 12345, got %d", resp.GetExp())
		}
	})

	t.Run("runtime error maps to gRPC code", func(t *testing.T) {
		resp, err := call(t, func(catena.TransportContext, string) (catena.RefreshTokenResult, catena.StatusResult) {
			return catena.RefreshTokenResult{}, catena.StatusWithCode(catena.StatusCodeUnauthenticated, "invalid access token")
		}, "test")

		assertGRPCCode(t, err, codes.Unauthenticated, "RefreshToken")

		if resp != nil {
			t.Errorf("expected nil response on error, got %v", resp)
		}
	})

	// With authorization disabled the server validates no token and no stream
	// ever expires, so a refresh always reports connected with no expiry. It would never
	// report connected false, which would make a compliant client reconnect in a loop
	t.Run("authorization disabled reports connected with no expiry", func(t *testing.T) {
		_, client := startWithServer(t, catena.ServerOptions{AuthzEnabled: false})

		t.Run("no token", func(t *testing.T) {
			ctx := metadata.NewOutgoingContext(context.Background(), metadata.MD{})

			resp, err := client.RefreshToken(ctx, &protos.RefreshTokenPayload{Reason: "test"})
			assertNoError(t, err)

			if !resp.GetConnected() {
				t.Error("expected connected true")
			}
			if resp.GetExp() != 0 {
				t.Errorf("expected exp 0, got %d", resp.GetExp())
			}
		})

		t.Run("invalid token", func(t *testing.T) {
			ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer not-a-jwt"))

			resp, err := client.RefreshToken(ctx, &protos.RefreshTokenPayload{Reason: "test"})
			assertNoError(t, err)

			if !resp.GetConnected() {
				t.Error("expected connected true")
			}
			if resp.GetExp() != 0 {
				t.Errorf("expected exp 0, got %d", resp.GetExp())
			}
		})
	})

	// End to end over a real server. Two Connect streams open with tokens that share a short expiry
	// and only stream A is refreshed. Stream B ends with a token-expired error. Stream A outlives the
	// original expiry and still receives broadcast updates
	//
	// This test is meant to be run with -race, from the sdks/go directory:
	// go test -race -count=1 -v -run 'TestTransport_RefreshToken/extends_stream_while_unrefreshed_stream_expires' ./pkg/transports/grpc/
	t.Run("extends stream while unrefreshed stream expires", func(t *testing.T) {
		ctx := context.Background()

		// Create a server with authorization enabled
		server, client := startWithServer(t, catena.ServerOptions{
			AuthzEnabled: true,
			JwtOptions: catena.JwtValidationOptions{
				InsecureSkipSignatureValidation: true,
			},
		})

		// The JWT library truncates exp to whole seconds by default, which would
		// make a sub-second expiry round to already expired. Keep millisecond precision
		// for this subtest only.
		prevPrecision := jwt.TimePrecision
		jwt.TimePrecision = time.Millisecond
		t.Cleanup(func() { jwt.TimePrecision = prevPrecision })

		// Both streams share the same short expiry
		const origLifetime = 300 * time.Millisecond
		origExp := time.Now().Add(origLifetime)
		tokenString := func(sid string, exp time.Time) string {
			token := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
				"sid":   sid,
				"scope": st2138.ScopeMon,
				"exp":   float64(exp.UnixNano()) / float64(time.Second), // fractional seconds allow a sub-second expiry
			})
			signed, err := token.SignedString(jwt.UnsafeAllowNoneSignatureType)
			if err != nil {
				t.Fatalf("sign token: %v", err)
			}
			return signed
		}

		type streamEvents struct {
			updates chan *protos.PushUpdates
			errCh   chan error
		}
		// openStream opens a Connect stream for the session and forwards whatever
		// it receives, including the error that ends it, to the returned channels.
		openStream := func(sid string) *streamEvents {
			streamCtx, cancel := context.WithCancel(metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", tokenString(sid, origExp))))
			t.Cleanup(cancel)
			stream, err := makeConnectRequest(t, client, streamCtx)
			assertNoError(t, err)

			events := &streamEvents{updates: make(chan *protos.PushUpdates, 16), errCh: make(chan error, 1)}
			go func() {
				for {
					msg, recvErr := stream.Recv()
					if recvErr != nil {
						events.errCh <- recvErr
						return
					}
					events.updates <- msg
				}
			}()
			return events
		}

		streamA := openStream("sid-a")
		streamB := openStream("sid-b")

		// Let both Connect calls register before refreshing.
		registerDeadline := time.Now().Add(2 * time.Second)
		for server.ConnectionCount() < 2 {
			if time.Now().After(registerDeadline) {
				t.Fatalf("streams did not register: %d connected", server.ConnectionCount())
			}
			time.Sleep(time.Millisecond)
		}

		newExp := time.Now().Add(time.Hour)
		refreshCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", tokenString("sid-a", newExp)))
		resp, err := client.RefreshToken(refreshCtx, &protos.RefreshTokenPayload{Reason: "extend stream A"})
		assertNoError(t, err)
		if !resp.GetConnected() {
			t.Error("expected connected true")
		}
		if resp.GetExp() != uint64(newExp.Unix()) {
			t.Errorf("expected exp %d, got %d", newExp.Unix(), resp.GetExp())
		}

		// Stream B is never refreshed, so it must end with a token-expired error.
		select {
		case recvErr := <-streamB.errCh:
			st, ok := status.FromError(recvErr)
			if !ok {
				t.Fatalf("expected gRPC status error, got %v", recvErr)
			}
			if st.Code() != codes.Unauthenticated {
				t.Errorf("expected Unauthenticated code, got %v", st.Code())
			}
			if st.Message() != "JWS token expired" {
				t.Errorf("expected message %q, got %q", "JWS token expired", st.Message())
			}
		case <-time.After(6 * time.Second):
			t.Fatal("timed out waiting for stream B to expire")
		}

		// Stream A got refreshed; the clock is already past its original expiry.
		select {
		case recvErr := <-streamA.errCh:
			t.Fatalf("stream A ended after its original token expired: %v", recvErr)
		default:
		}

		const oid = "refresh/after-expiry"
		server.BroadcastUpdate(0, oid, int32(42), st2138.ScopeMon)

		// Wait for the broadcast to reach stream A
		// Skips any message that is not the broadcast
		deadline := time.After(2 * time.Second)
		for {
			select {
			case msg := <-streamA.updates:
				if msg.GetValue().GetOid() != oid {
					continue
				}
				assertInt32Value(t, assertPushUpdateValue(t, msg, 0, oid), 42)
				return
			case recvErr := <-streamA.errCh:
				t.Fatalf("stream A ended before receiving the broadcast: %v", recvErr)
			case <-deadline:
				t.Fatal("timed out waiting for stream A to receive the broadcast")
			}
		}
	})
}

// =============================================================================
// Test: AddLanguage / LanguagePackRequest
// =============================================================================

func TestTransport_AddLanguage_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	var gotSlot uint16
	var gotLanguage string
	var gotPack catena.LanguagePack
	runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
		gotSlot = req.Slot
		gotLanguage = req.Language
		gotPack = req.LanguagePack
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := client.AddLanguage(ctx, &protos.AddLanguagePayload{
		Slot:     0,
		Language: "nl",
		LanguagePack: &protos.LanguagePack{
			Name:  "Global Dutch",
			Words: map[string]string{"greeting": "Hallo", "parting": "Tot ziens"},
		},
	})
	assertNoError(t, err)

	if gotSlot != 0 {
		t.Errorf("expected slot 0, got %d", gotSlot)
	}
	if gotLanguage != "nl" {
		t.Errorf("expected language %q, got %q", "nl", gotLanguage)
	}
	if gotPack.GetName() != "Global Dutch" {
		t.Errorf("expected pack name %q, got %q", "Global Dutch", gotPack.GetName())
	}
	if gotPack.GetWords()["greeting"] != "Hallo" {
		t.Errorf("expected greeting %q, got %q", "Hallo", gotPack.GetWords()["greeting"])
	}
}

// Language and pack presence are validated by the server layer, not the
// transport, so only transport-owned validation (slot range) is asserted here.
func TestTransport_AddLanguage_InvalidArgument(t *testing.T) {
	tests := []struct {
		name string
		req  *protos.AddLanguagePayload
	}{
		{
			name: "slot out of range",
			req: &protos.AddLanguagePayload{
				Slot:         uint32(1) << 20,
				Language:     "nl",
				LanguagePack: &protos.LanguagePack{Name: "Global Dutch"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
			defer cleanup()

			client, clientCleanup := setupGRPCClient(t, ctx, lis)
			defer clientCleanup()

			_, err := client.AddLanguage(ctx, tt.req)
			assertGRPCCode(t, err, codes.InvalidArgument, "AddLanguage invalid argument")
		})
	}
}

func TestTransport_LanguagePackRequest_Success(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		if req.Language != "nl" {
			return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeNotFound, "language not found")
		}
		return catena.NewLanguagePack().
			WithName("Global Dutch").
			WithWords(map[string]string{
				"greeting": "Hallo",
				"parting":  "Tot ziens",
			}), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	resp, err := client.LanguagePackRequest(ctx, &protos.LanguagePackRequestPayload{Slot: 0, Language: "nl"})
	assertNoError(t, err)

	if resp.GetLanguage() != "nl" {
		t.Errorf("expected language %q, got %q", "nl", resp.GetLanguage())
	}
	pack := resp.GetLanguagePack()
	if pack == nil {
		t.Fatal("expected language pack, got nil")
	}
	if pack.GetName() != "Global Dutch" {
		t.Errorf("expected pack name %q, got %q", "Global Dutch", pack.GetName())
	}
	if pack.GetWords()["parting"] != "Tot ziens" {
		t.Errorf("expected parting %q, got %q", "Tot ziens", pack.GetWords()["parting"])
	}
}

func TestTransport_LanguagePackRequest_NotFound(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeNotFound, "language not found")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := client.LanguagePackRequest(ctx, &protos.LanguagePackRequestPayload{Slot: 0, Language: "zz"})
	assertGRPCCode(t, err, codes.NotFound, "LanguagePackRequest not found")
}

// A handler that reports OK but leaves the wrapped Proto nil has violated its
// contract; the transport must surface Internal rather than return an empty
// pack (mirrors REST GET and GetParam).
func TestTransport_LanguagePackRequest_NilProtoOnOk(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := client.LanguagePackRequest(ctx, &protos.LanguagePackRequestPayload{Slot: 0, Language: "nl"})
	assertGRPCCode(t, err, codes.Internal, "LanguagePackRequest nil proto on OK")
}

func TestTransport_LanguagePackRequest_InvalidSlot(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := client.LanguagePackRequest(ctx, &protos.LanguagePackRequestPayload{Slot: uint32(1) << 20, Language: "nl"})
	assertGRPCCode(t, err, codes.InvalidArgument, "LanguagePackRequest invalid slot")
}

func TestTransport_AddLanguage_HandlerError(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeInternal, "boom")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := client.AddLanguage(ctx, &protos.AddLanguagePayload{
		Slot:         0,
		Language:     "nl",
		LanguagePack: &protos.LanguagePack{Name: "Global Dutch"},
	})
	assertGRPCCode(t, err, codes.Internal, "AddLanguage handler error")
}

// =============================================================================
// Test: gRPC Health
// =============================================================================

func TestTransport_Health_Enabled(t *testing.T) {
	ctx := context.Background()
	transport, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	conn, err := dialTestServer(ctx, lis)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	client := healthpb.NewHealthClient(conn)
	resp, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("expected SERVING, got %v", resp.Status)
	}

	// Shutdown flips the service to NOT_SERVING so probes stop routing to us.
	transport.healthServer.Shutdown()
	resp, err = client.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("Check after shutdown failed: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Errorf("expected NOT_SERVING after shutdown, got %v", resp.Status)
	}
}

func TestTransport_Health_Disabled(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportHealthDisabled())
	defer cleanup()

	conn, err := dialTestServer(ctx, lis)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	_, err = healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("expected Unimplemented when health is disabled, got: %v", err)
	}
}

// =============================================================================
// Test: gRPC Reflection
// =============================================================================

func TestTransport_Reflection_Enabled(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportReflection(true))
	defer cleanup()

	conn, err := dialTestServer(ctx, lis)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	// Use reflection client to list services
	refClient := grpc_reflection_v1.NewServerReflectionClient(conn)
	stream, err := refClient.ServerReflectionInfo(ctx)
	if err != nil {
		t.Fatalf("ServerReflectionInfo failed: %v", err)
	}

	// Request list of services
	err = stream.Send(&grpc_reflection_v1.ServerReflectionRequest{
		MessageRequest: &grpc_reflection_v1.ServerReflectionRequest_ListServices{
			ListServices: "",
		},
	})
	if err != nil {
		t.Fatalf("stream.Send failed: %v", err)
	}

	resp, err := stream.Recv()
	if err != nil {
		t.Fatalf("stream.Recv failed: %v", err)
	}

	listServicesResp := resp.GetListServicesResponse()
	if listServicesResp == nil {
		t.Fatal("expected ListServicesResponse, got nil")
	}

	// Verify CatenaService is listed
	found := false
	for _, svc := range listServicesResp.Service {
		if svc.Name == "st2138.CatenaService" {
			found = true
			break
		}
	}
	if !found {
		t.Error("CatenaService not found in reflection services list")
	}

	// Note: cleanup() handles shutdown automatically via defer
}

func TestTransport_Reflection_Disabled(t *testing.T) {
	ctx := context.Background()
	_, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	conn, err := dialTestServer(ctx, lis)
	if err != nil {
		t.Fatalf("failed to dial: %v", err)
	}
	defer conn.Close()

	// Try to use reflection client - should fail
	refClient := grpc_reflection_v1.NewServerReflectionClient(conn)
	stream, err := refClient.ServerReflectionInfo(ctx)
	if err != nil {
		// Some implementations may fail at stream creation
		assertGRPCError(t, err, codes.Unimplemented)
		return
	}

	// Request list of services
	err = stream.Send(&grpc_reflection_v1.ServerReflectionRequest{
		MessageRequest: &grpc_reflection_v1.ServerReflectionRequest_ListServices{
			ListServices: "",
		},
	})
	if err != nil {
		assertGRPCError(t, err, codes.Unimplemented)
		return
	}

	_, err = stream.Recv()
	assertGRPCError(t, err, codes.Unimplemented)
}

// =============================================================================
// Test: Concurrent Clients
// =============================================================================

func TestTransport_ConcurrentClients(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		value, _ := st2138.ToValue(int32(42))
		return catena.Reply(value)
	}

	numClients := 10
	results := make(chan error, numClients)

	for i := 0; i < numClients; i++ {
		go func() {
			client, cleanup := setupGRPCClient(t, ctx, lis)
			defer cleanup()

			_, err := makeGetValueRequest(t, client, ctx, 0, "device.param1")
			results <- err
		}()
	}

	// Check all clients succeeded
	for i := 0; i < numClients; i++ {
		err := <-results
		if err != nil {
			t.Errorf("client %d failed: %v", i, err)
		}
	}
}

// =============================================================================
// Test: Handler per Slot
// =============================================================================

func TestTransport_DifferentHandlersPerSlot(t *testing.T) {
	ctx := context.Background()
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0, 1})
	defer cleanup()

	// Register different handlers for each slot
	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		if req.Slot == 0 {
			value, _ := st2138.ToValue(int32(100))
			return catena.Reply(value)
		}
		if req.Slot == 1 {
			value, _ := st2138.ToValue(int32(200))
			return catena.Reply(value)
		}
		return catena.ReplyError[st2138.Value](catena.StatusCodeNotFound, "slot not found")
	}

	client, cleanup := setupGRPCClient(t, ctx, lis)
	defer cleanup()

	// Test slot 0
	resp0, err := makeGetValueRequest(t, client, ctx, 0, "device.param1")
	assertNoError(t, err)
	assertInt32Value(t, resp0, 100)

	// Test slot 1
	resp1, err := makeGetValueRequest(t, client, ctx, 1, "device.param1")
	assertNoError(t, err)
	assertInt32Value(t, resp1, 200)
}

// =============================================================================
// Integration Tests: Start() and Shutdown()
// =============================================================================

// TestServer_Start_EndpointsReachable tests that the server starts successfully
// and endpoints are reachable over real TCP connections
func TestTransport_Start_EndpointsReachable(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	shutdownCalled := false
	transport := NewTransport(testOptions(0))
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.Slots = []uint16{0, 1}
	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		shutdownCalled = true
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	// Register handlers
	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		value, _ := st2138.ToValue(int32(42))
		return catena.Reply(value)
	}

	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		device, err := st2138.NewDevice(req.Slot).
			WithDetailLevel(st2138.DetailLevelFull).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return []st2138.DeviceComponent{st2138.ComponentDevice(&device)}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	// Start server in background. Port 0 makes net.Listen pick an available
	// port; read the bound address back from the listener after Start.
	if err := transport.Start(context.Background(), runtime); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	// Create real gRPC client connection
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	addr := transport.listener.Addr().String()
	conn, err := grpc.DialContext(ctx, addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		transport.Shutdown(context.Background())
		t.Fatalf("failed to connect to server at %s: %v", addr, err)
	}
	defer conn.Close()

	client := rpc.NewCatenaServiceClient(conn)

	// Test 1: GetPopulatedSlots
	t.Run("GetPopulatedSlots", func(t *testing.T) {
		resp, err := client.GetPopulatedSlots(ctx, &protos.Empty{})
		assertNoError(t, err)
		assertSlotList(t, resp, []uint32{0, 1})
	})

	// Test 2: GetValue
	t.Run("GetValue", func(t *testing.T) {
		resp, err := client.GetValue(ctx, &protos.GetValuePayload{
			Slot: 0,
			Oid:  "device.param1",
		})
		assertNoError(t, err)
		assertInt32Value(t, resp, 42)
	})

	// Test 3: DeviceRequest (streaming)
	t.Run("DeviceRequest", func(t *testing.T) {
		stream, err := client.DeviceRequest(ctx, &protos.DeviceRequestPayload{Slot: 1})
		assertNoError(t, err)

		msg, err := stream.Recv()
		assertNoError(t, err)

		device := msg.GetDevice()
		assertDevice(t, device, 1)
	})

	// Shutdown server gracefully
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := transport.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("failed to shutdown server: %v", err)
	}
	if !shutdownCalled {
		t.Error("expected shutdown transports callback to be called, but it was not")
	}
}

// TestServer_Shutdown_GracefulConnectionClose tests that Shutdown() properly
// closes active connections
func TestTransport_Shutdown_GracefulConnectionClose(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	transport := NewTransport(testOptions(0))
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.WithConnection(transporttest.MakeTestConnection(1))
	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	// Start server in background. Port 0 lets net.Listen pick an available
	// port; read the bound address back from the listener after Start.
	if err := transport.Start(context.Background(), runtime); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	// Create client and establish streaming connection.
	// grpc.WithBlock() blocks until the listener accepts, so no startup sleep
	// is required.
	ctx := context.Background()
	addr := transport.listener.Addr().String()
	conn, err := grpc.DialContext(ctx, addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		transport.Shutdown(context.Background())
		t.Fatalf("failed to connect to server at %s: %v", addr, err)
	}
	defer conn.Close()

	client := rpc.NewCatenaServiceClient(conn)

	// Establish Connect stream (long-lived connection)
	stream, err := client.Connect(ctx, &protos.ConnectPayload{})
	if err != nil {
		transport.Shutdown(context.Background())
		t.Fatalf("Connect failed: %v", err)
	}

	// Shutdown server while connection is active
	shutdownComplete := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		transport.Shutdown(ctx)
		close(shutdownComplete)
	}()
	// Verify shutdown completes
	select {
	case <-shutdownComplete:
		// Success
	case <-time.After(5 * time.Second):
		t.Error("Shutdown() did not complete within timeout")
	}

	// Verify connection gets closed
	_, err = stream.Recv()
	if err == nil {
		t.Error("expected stream to be closed after shutdown, but received message")
	}

}

func TestTransport_Shutdown_ReturnsContextErrorWhenForced(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	transport := NewTransport(testOptions(0))
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.WithConnection(transporttest.MakeTestConnection(1))
	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	if err := transport.Start(context.Background(), runtime); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	addr := transport.listener.Addr().String()
	conn, err := grpc.DialContext(context.Background(), addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		transport.Shutdown(context.Background())
		t.Fatalf("failed to connect to server at %s: %v", addr, err)
	}
	defer conn.Close()

	client := rpc.NewCatenaServiceClient(conn)
	stream, err := client.Connect(context.Background(), &protos.ConnectPayload{})
	if err != nil {
		transport.Shutdown(context.Background())
		t.Fatalf("Connect failed: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err = transport.Shutdown(shutdownCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected shutdown to return deadline exceeded, got %v", err)
	}

	if _, recvErr := stream.Recv(); recvErr == nil {
		t.Fatal("expected stream to be closed after forced shutdown")
	}
}

func TestTransport_Shutdown_IgnoresClosedListener(t *testing.T) {
	transport := NewTransport(testOptions(1234))

	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}
	transport.listener = listener
	transport.runtime = runtime

	if err := listener.Close(); err != nil {
		t.Fatalf("failed to pre-close listener: %v", err)
	}

	if err := transport.Shutdown(context.Background()); err != nil {
		t.Fatalf("expected nil shutdown error for pre-closed listener, got %v", err)
	}

	if transport.listener != nil {
		t.Fatal("expected shutdown to clear listener reference")
	}
}

// TestServer_Start_PortAlreadyInUse tests that Start() handles port conflicts
func TestTransport_Start_PortAlreadyInUse(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	// Find an available port and create a listener to block it
	portListener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("failed to create listener for test: %v", err)
	}
	port := portListener.Addr().(*net.TCPAddr).Port
	defer portListener.Close()

	transport := NewTransport(testOptions(port))

	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	// Try to start on the already-occupied port
	err = transport.Start(context.Background(), runtime)
	if err == nil {
		transport.Shutdown(context.Background())
		t.Error("expected Start() to fail on occupied port, but it succeeded")
	}
}

// TestServer_MultipleClients_RealNetwork tests concurrent clients over real TCP
func TestTransport_MultipleClients_RealNetwork(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		value, _ := st2138.ToValue(int32(99))
		return catena.Reply(value)
	}

	// Use port 0 so net.Listen picks an available port; read the bound
	// address back from the listener after Start to avoid a TOCTOU race
	// between Close() and rebind.
	transport := NewTransport(testOptions(0))

	runtime.ShutdownTransportConnsFn = func(gotCtx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	// Start server synchronously so the listener is ready before we dial.
	if err := transport.Start(context.Background(), runtime); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer transport.Shutdown(context.Background())

	addr := transport.listener.Addr().String()

	// Launch multiple concurrent clients. grpc.WithBlock() in each dial below
	// waits for the listener to be ready, so no startup sleep is required.
	numClients := 5
	results := make(chan error, numClients)
	for i := 0; i < numClients; i++ {
		go func(clientID int) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			conn, err := grpc.DialContext(ctx, addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
			if err != nil {
				results <- fmt.Errorf("client %d: dial failed: %w", clientID, err)
				return
			}
			defer conn.Close()

			client := rpc.NewCatenaServiceClient(conn)
			resp, err := client.GetValue(ctx, &protos.GetValuePayload{
				Slot: 0,
				Oid:  "test.param",
			})
			if err != nil {
				results <- fmt.Errorf("client %d: GetValue failed: %w", clientID, err)
				return
			}

			if resp.GetInt32Value() != 99 {
				results <- fmt.Errorf("client %d: expected 99, got %d", clientID, resp.GetInt32Value())
				return
			}

			results <- nil
		}(i)
	}

	// Check all clients succeeded
	for i := 0; i < numClients; i++ {
		err := <-results
		if err != nil {
			t.Errorf("client failed: %v", err)
		}
	}
}

// TestTransport_MaxRecvMsgSize verifies the size limits reach grpc.NewServer.
func TestTransport_MaxRecvMsgSize(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	opts := DefaultOptions()
	opts.MaxRecvMsgSize = 1024
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportOptions(opts))
	defer cleanup()

	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	_, err := makeSetValueRequest(t, client, ctx, 0, "device.param1", strings.Repeat("x", 2048))
	assertGRPCCode(t, err, codes.ResourceExhausted, "oversized SetValue")
}

type collectingAssetStream struct {
	chunks []st2138.Asset
}

func (s *collectingAssetStream) Send(chunk st2138.Asset) error {
	s.chunks = append(s.chunks, chunk)
	return nil
}

func TestTransport_DefaultOptions_StreamLargeAsset(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	// Create a large asset that is larger than the default MaxSendMsgSize
	data := bytes.Repeat([]byte{0xAB}, 5*DefaultOptions().MaxSendMsgSize)

	// Read the asset and collect the chunks
	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		stream := &collectingAssetStream{}
		res := catena.SendAssetChunks(req.Slot, req.Fqoid, stream, st2138.ToPayload(data, "application/octet-stream", "big.bin"), true)
		return stream.chunks, res
	}

	client, clientCleanup := setupGRPCClient(t, ctx, lis)
	defer clientCleanup()

	stream, err := makeExternalObjectRequest(t, client, ctx, 0, "device.asset")
	assertNoError(t, err)

	var got []byte
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}

		assertNoError(t, err)

		got = append(got, msg.GetPayload().GetPayload()...)
	}

	if !bytes.Equal(got, data) {
		t.Fatalf("reassembled asset mismatch: got %d bytes, want %d", len(got), len(data))
	}
}

func TestTransport_MaxConnectionAge(t *testing.T) {
	t.Run("below jitter floor", func(t *testing.T) {
		opts := testOptions(0)
		opts.MaxConnectionAge = minMaxConnectionAge - 1*time.Nanosecond

		transport := NewTransport(opts)
		if transport.initErr == nil {
			t.Fatal("expected initErr to be set")
		}
		if transport.grpcServer != nil {
			t.Fatal("expected no server to be created")
		}

		runtime := transporttest.MakeStubServerRuntime(t)
		err := transport.Start(context.Background(), runtime)
		if err == nil {
			t.Fatal("expected Start to return the MaxConnectionAge error, got nil")
		}
		if !strings.Contains(err.Error(), "MaxConnectionAge") {
			t.Fatalf("expected MaxConnectionAge error, got %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := transport.Shutdown(ctx); err != nil {
			t.Errorf("expected Shutdown to be a no-op, got: %v", err)
		}
	})

	t.Run("at jitter boundary succeeds", func(t *testing.T) {
		opts := testOptions(0)
		opts.MaxConnectionAge = minMaxConnectionAge

		transport := NewTransport(opts)
		if transport.initErr != nil {
			t.Fatalf("unexpected initErr: %v", transport.initErr)
		}
		if transport.grpcServer != nil {
			transport.grpcServer.Stop()
		}
	})

	t.Run("does not reap active connection", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		const age = 50 * time.Millisecond
		const wait = age + 150*time.Millisecond
		opts := DefaultOptions()
		opts.MaxConnectionAge = age
		_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportOptions(opts))
		defer cleanup()

		connection := transporttest.MakeTestConnection(1)
		runtime.WithConnection(connection)

		client, clientCleanup := setupGRPCClient(t, ctx, lis)
		defer clientCleanup()

		stream, err := makeConnectRequest(t, client, ctx)
		assertNoError(t, err)

		push := func(v int32) {
			t.Helper()

			connection.Updates <- &protos.PushUpdates{
				Slot: 0,
				Kind: &protos.PushUpdates_Value{
					Value: &protos.PushUpdates_PushValue{
						Oid:   "device.param1",
						Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: v}},
					},
				},
			}

			assertInt32Value(t, assertPushUpdateValue(t, receivePushUpdate(t, stream), 0, "device.param1"), v)
		}

		push(1)
		time.Sleep(wait)
		push(2)
	})
}

// TestTransport_MaxConnectionIdle_DoesNotReapActiveConnection verifies that
// an open Connect stream keeps its connection out of idle reaping
func TestTransport_MaxConnectionIdle_DoesNotReapActiveConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	const idle = 50 * time.Millisecond
	opts := DefaultOptions()
	opts.MaxConnectionIdle = idle
	_, runtime, lis, cleanup := setupTestTransport(t, []uint16{0}, withTestTransportOptions(opts))
	defer cleanup()

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	conn, err := dialTestServer(ctx, lis)
	assertNoError(t, err)
	defer conn.Close()

	client := rpc.NewCatenaServiceClient(conn)

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()
	stream, err := makeConnectRequest(t, client, streamCtx)
	assertNoError(t, err)

	push := func(v int32) {
		t.Helper()
		connection.Updates <- &protos.PushUpdates{
			Slot: 0,
			Kind: &protos.PushUpdates_Value{
				Value: &protos.PushUpdates_PushValue{
					Oid:   "device.param1",
					Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: v}},
				},
			},
		}
		assertInt32Value(t, assertPushUpdateValue(t, receivePushUpdate(t, stream), 0, "device.param1"), v)
	}

	push(1)

	time.Sleep(5 * idle)
	if s := conn.GetState(); s != connectivity.Ready {
		t.Fatalf("expected connection to stay READY while Connect is open, got %v", s)
	}
	push(2)

	// With the stream closed the connection has no active RPCs, so it is reaped.
	streamCancel()
	if !conn.WaitForStateChange(ctx, connectivity.Ready) {
		t.Fatal("connection was not reaped after the Connect stream ended")
	}
}

// A request carrying request-start metadata reaches the handler with the parsed
// start time and a server-stamped received time. This needs a real server
// because the stub runtime only sees the raw TransportContext.
func TestTransport_RequestStartReachesHandler(t *testing.T) {
	ctx := context.Background()
	transport, _, lis, cleanup := setupTestTransport(t, []uint16{0})
	defer cleanup()

	srv, err := catena.NewServer(config.ServerOptions{})
	if err != nil {
		t.Fatalf("NewServer() failed: %v", err)
	}
	transport.runtime = srv.(catena.ServerRuntime)

	const startMillis = int64(1700000000123)
	var gotStart, gotReceived time.Time
	var gotPresent bool
	value, _ := st2138.ToValue(int32(42))
	srv.RegisterGetValueHandler(0, func(ctx catena.HandlerContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		gotStart, gotPresent = ctx.RequestStart()
		gotReceived = ctx.RequestReceived()
		return catena.Reply(value)
	})

	client, cleanupClient := setupGRPCClient(t, ctx, lis)
	defer cleanupClient()

	callCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs("request-start", fmt.Sprint(startMillis)))
	if _, err := makeGetValueRequest(t, client, callCtx, 0, "brightness"); err != nil {
		t.Fatalf("GetValue failed: %v", err)
	}

	if !gotPresent || !gotStart.Equal(time.UnixMilli(startMillis)) {
		t.Errorf("expected parsed start %v, got %v (present=%v)", time.UnixMilli(startMillis), gotStart, gotPresent)
	}
	if gotReceived.IsZero() {
		t.Error("expected non-zero received time")
	}
}

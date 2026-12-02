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
 * @brief Test for the REST transport for the Catena SDK.
 * @file rest_transport_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Christian Twarog (christian.twarog@rossvideo.com)
 * @author Nelson Daniels (nelson.daniels@rossvideo.com)
 * @author Andrew Brown (andrew.brown@rossvideo.com)
 * @date 2026-05-14
 */

package rest

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rossvideo/catena/sdks/go/pkg/catena"
	"github.com/rossvideo/catena/sdks/go/pkg/config"
	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
	"github.com/rossvideo/catena/sdks/go/pkg/transports/internal/transporttest"
	"google.golang.org/protobuf/proto"
)

func makeTestTransport(tb testing.TB) (*Transport, *transporttest.StubServerRuntime) {
	transport := NewTransport(config.RestOptions{Port: 8080, WriteTimeout: 1 * time.Second, MaxBodyBytes: -1, MaxAssetBodyBytes: -1})
	stubRuntime := transporttest.MakeStubServerRuntime(tb)
	stubRuntime.Dev = true
	transport.runtime = stubRuntime
	return transport, stubRuntime
}

func TestTransport_New(t *testing.T) {
	expected := 1234
	transport := NewTransport(config.RestOptions{Port: expected})
	if transport == nil {
		t.Fatal("NewTransport returned nil")
	}
	if transport.port != expected {
		t.Errorf("expected port %d, got %d", expected, transport.port)
	}
}

func TestTransport_PropagatesTransportContext(t *testing.T) {
	headers := map[string]string{
		"Authorization": "Bearer rest-token",
		"X-Test-Tenant": "tenant-a",
		"Content-Type":  "application/json",
	}
	assertContext := func(t *testing.T, ctx catena.TransportContext) {
		t.Helper()
		if ctx.AccessToken != headers["Authorization"] {
			t.Errorf("expected access token %q, got %q", headers["Authorization"], ctx.AccessToken)
		}
		if got := ctx.Metadata["X-Test-Tenant"]; len(got) != 1 || got[0] != headers["X-Test-Tenant"] {
			t.Errorf("expected X-Test-Tenant metadata %q, got %v", headers["X-Test-Tenant"], got)
		}
		if got := ctx.Metadata["Authorization"]; len(got) != 1 || got[0] != headers["Authorization"] {
			t.Errorf("expected Authorization metadata %q, got %v", headers["Authorization"], got)
		}
		if ctx.Ctx == nil {
			t.Error("expected the request context to be propagated, got nil")
		}
	}

	tests := []struct {
		name  string
		run   func(t *testing.T, transport *Transport)
		setup func(t *testing.T, runtime *transporttest.StubServerRuntime)
	}{
		{
			name: "get populated slots",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.GetSlotsFn = func(ctx catena.TransportContext) ([]uint16, catena.StatusResult) {
					assertContext(t, ctx)
					return []uint16{0}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/devices", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "get device",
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
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0", "", headers)
				assertStatus(t, rec, http.StatusOK)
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
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/value/brightness", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "get param",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
					assertContext(t, ctx)
					if req.Kind != st2138.ComponentKindParam || req.Fqoid != "brightness" {
						t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
					}
					param, err := st2138.NewParamInt32(42).Build()
					if err != nil {
						t.Fatalf("expected no error for builder with valid value, got %v", err)
					}
					return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/param/brightness", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "set value",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
					assertContext(t, ctx)
					return catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodPut, "/st2138-api/v1/0/value/brightness", `{"int32_value": 42}`, headers)
				assertStatus(t, rec, http.StatusNoContent)
			},
		},
		{
			name: "set values",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
					assertContext(t, ctx)
					return catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodPut, "/st2138-api/v1/0/values",
					`{"values":[{"oid":"a","value":{"int32_value":1}}]}`, headers)
				assertStatus(t, rec, http.StatusNoContent)
			},
		},
		{
			name: "get asset",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
					assertContext(t, ctx)
					asset, _ := st2138.ToAsset(st2138.DataPayload{Payload: []byte("asset")}, false)
					return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/logo", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "execute command",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
					assertContext(t, ctx)
					return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodPost, "/st2138-api/v1/0/command/reboot", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "param info",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
					assertContext(t, ctx)
					return []st2138.ParamInfo{
						st2138.NewParamInfo("text_box", nil, st2138.ParamTypeString, "", 0),
					}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/text_box", "", headers)
				assertStatus(t, rec, http.StatusOK)
			},
		},
		{
			name: "languages",
			setup: func(t *testing.T, runtime *transporttest.StubServerRuntime) {
				runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
					assertContext(t, ctx)
					return []string{"en", "fr"}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}
			},
			run: func(t *testing.T, transport *Transport) {
				rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/languages", "", headers)
				assertStatus(t, rec, http.StatusOK)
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
			run: func(t *testing.T, transport *Transport) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/connect", nil).WithContext(ctx)
				for key, value := range headers {
					req.Header.Set(key, value)
				}
				rec := httptest.NewRecorder()
				go transport.mux.ServeHTTP(rec, req)
				time.Sleep(50 * time.Millisecond)
				cancel()
				time.Sleep(50 * time.Millisecond)
				assertStatus(t, rec, http.StatusOK)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport, runtime := makeTestTransport(t)
			tt.setup(t, runtime)
			tt.run(t, transport)
		})
	}
}

func TestTransport_GetDevice_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	device, err := st2138.NewDevice(0).
		WithDetailLevel(st2138.DetailLevelFull).Build()
	if err != nil {
		t.Fatalf("expected no error for builder with valid value, got %v", err)
	}

	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		handlerCalled = true
		if req.Slot != 0 {
			t.Errorf("expected slot 0, got %d", req.Slot)
		}
		return []st2138.DeviceComponent{st2138.ComponentDevice(&device)}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")
	if !handlerCalled {
		t.Error("registered handler was not called")
	}
}

// TestTransport_GetDevice_AggregatesComponents verifies the unary device route
// assembles a multi-chunk stream (device skeleton plus param, command, shared
// constraint, menu, and language-pack components) into one device JSON body.
func TestTransport_GetDevice_AggregatesComponents(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		brightness, err := st2138.NewParamInt32(50).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		reset, err := st2138.NewParamEmpty().Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		menu, err := st2138.NewMenu().WithParamOids("brightness").Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		device, err := st2138.NewDevice(req.Slot).WithDetailLevel(st2138.DetailLevelFull).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		rangeConstraint, err := st2138.NewConstraintInt32Range(0, 100, 1).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return []st2138.DeviceComponent{
			st2138.ComponentDevice(&device),
			st2138.ComponentParam("brightness", &brightness),
			st2138.ComponentCommand("reset", &reset),
			st2138.ComponentConstraint("range", &rangeConstraint),
			st2138.ComponentMenu("status/main", &menu),
			st2138.ComponentLanguagePack("en", "English", map[string]string{"greeting": "Hello"}),
		}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0", "")
	assertStatus(t, rec, http.StatusOK)

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	params, _ := result["params"].(map[string]any)
	if _, ok := params["brightness"]; !ok {
		t.Error("expected aggregated 'brightness' param in device body")
	}
	commands, _ := result["commands"].(map[string]any)
	if _, ok := commands["reset"]; !ok {
		t.Error("expected aggregated 'reset' command in device body")
	}
	constraints, _ := result["constraints"].(map[string]any)
	if _, ok := constraints["range"]; !ok {
		t.Error("expected aggregated 'range' constraint in device body")
	}
	menuGroups, _ := result["menu_groups"].(map[string]any)
	statusGroup, _ := menuGroups["status"].(map[string]any)
	menus, _ := statusGroup["menus"].(map[string]any)
	if _, ok := menus["main"]; !ok {
		t.Error("expected aggregated 'status/main' menu in device body")
	}
	languagePacks, _ := result["language_packs"].(map[string]any)
	packs, _ := languagePacks["packs"].(map[string]any)
	if _, ok := packs["en"]; !ok {
		t.Error("expected aggregated 'en' language pack in device body")
	}
}

// TestTransport_GetDevice_EmptyStream verifies a handler that reports success
// without sending any chunk is surfaced as an internal error on the unary route.
func TestTransport_GetDevice_EmptyStream(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0", "")
	assertStatus(t, rec, http.StatusInternalServerError)
}

func TestTransport_DeviceStream(t *testing.T) {
	t.Run("StreamRoute", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
			brightness, err := st2138.NewParamInt32(50).Build()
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
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		body := rec.Body.String()
		if dataCount := strings.Count(body, "data:"); dataCount != 2 {
			t.Errorf("expected 2 SSE data events, got %d\nbody:\n%s", dataCount, body)
		}
		if !strings.Contains(body, `"device"`) {
			t.Errorf("expected a device-kind SSE event, got body:\n%s", body)
		}
		if !strings.Contains(body, `"brightness"`) {
			t.Errorf("expected a param-kind SSE event for 'brightness', got body:\n%s", body)
		}
	})

	// If the handler errors before sending anything, the stream has not committed
	// a status yet, so the transport can still report the error as an HTTP status.
	t.Run("StreamErrorNoneSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "device not found")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/stream", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "device not found") {
			t.Errorf("expected 'device not found' message, got %q", err)
		}
	})

	// A mid-stream error is reported in-band as an SSE error event once chunks
	// have already been sent.
	t.Run("StreamErrorAfterSomeSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
			device, err := st2138.NewDevice(req.Slot).Build()
			if err != nil {
				t.Fatalf("expected no error for builder with valid value, got %v", err)
			}
			return []st2138.DeviceComponent{
				st2138.ComponentDevice(&device),
			}, catena.StatusWithCode(catena.StatusCodeInternal, "internal error")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")
		body := rec.Body.String()
		if !strings.Contains(body, "event: error\n") {
			t.Errorf("expected an SSE error event, got body:\n%s", body)
		}
		if !strings.Contains(body, `"code":500`) {
			t.Errorf("expected the error event to carry status code 500, got body:\n%s", body)
		}
	})

	// A successful handler that streams nothing yields a well-formed empty event
	// stream (200), not an error.
	t.Run("StreamEmptyOk", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/stream", "")
		assertStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Errorf("expected Content-Type 'text/event-stream', got %q", ct)
		}
		if body := rec.Body.String(); strings.Contains(body, "data:") {
			t.Errorf("expected no data events, got %q", body)
		}
	})

	t.Run("MethodNotAllowed", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/stream", "")
		assertStatus(t, rec, http.StatusMethodNotAllowed)
	})
}

func TestTransport_GetDevice_NotFound(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		handlerCalled = true
		if req.Slot != 99 {
			t.Errorf("expected slot 99, got %d", req.Slot)
		}
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "device not found")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/99", "")
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusOK {
		t.Errorf("expected status %d or %d, got %d", http.StatusNotFound, http.StatusOK, rec.Code)
	}
	if !handlerCalled {
		t.Error("registered handler should not have been called")
	}
}

func TestTransport_GetDevice_InvalidSlot(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.GetDeviceFn = func(ctx catena.TransportContext, req catena.GetDeviceRequest) ([]st2138.DeviceComponent, catena.StatusResult) {
		handlerCalled = true
		if req.Slot != 0 {
			t.Errorf("expected slot 0, got %d", req.Slot)
		}
		return nil, catena.StatusWithCode(catena.StatusCodeInvalidArgument, "invalid slot")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/invalid", "")
	if rec.Code == http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
	if handlerCalled {
		t.Error("registered handler should not have been called")
	}
}

func TestTransport_GetValue_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	value, _ := st2138.ToValue(int32(42))
	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		if req.Fqoid != "brightness" {
			t.Errorf("expected fqoid 'brightness', got %s", req.Fqoid)
		}
		return catena.Reply(value)
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/value/brightness", "")
	assertStatus(t, rec, http.StatusOK)
}

func TestTransport_GetParam_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		handlerCalled = true
		if req.Kind != st2138.ComponentKindParam || req.Fqoid != "text_box" {
			t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
		}
		param, err := st2138.NewParamString("Hello, World!").
			WithName(st2138.PolyglotText{"en": "Text Box", "es": "Caja de Texto"}).
			Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param/text_box", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")
	if !handlerCalled {
		t.Error("registered handler was not called")
	}
	body := rec.Body.String()
	if !strings.HasPrefix(strings.TrimSpace(body), `{"oid":`) {
		t.Errorf("GetParam body should be an unwrapped component_param, got %s", body)
	}
	assertBodyContains(t, rec, `"oid":"text_box"`)
	assertBodyContains(t, rec, `"string_value":"Hello, World!"`)
	assertBodyContains(t, rec, `"type":"STRING"`)
}

func TestTransport_GetParam_NestedFqoid(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		if req.Kind != st2138.ComponentKindParam || req.Fqoid != "parent/child" {
			t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
		}

		param, err := st2138.NewParamInt32(7).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param/parent/child", "")
	assertStatus(t, rec, http.StatusOK)
	assertBodyContains(t, rec, `"oid":"parent/child"`)
}

func TestTransport_GetParam_MissingFqoid(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param", "")
	assertStatus(t, rec, http.StatusBadRequest)
}

func TestTransport_GetParam_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/param/text_box", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
}

func TestTransport_GetParam_HandlerError(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		if req.Kind != st2138.ComponentKindParam {
			t.Errorf("expected kind PARAM, got %v", req.Kind)
		}
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeNotFound, "param not found")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param/missing", "")
	assertStatus(t, rec, http.StatusNotFound)
}

// TestTransport_GetParam_EmitsZeroValues verifies the param response keeps
// meaningful proto3 zero values that the default (omit-empty) marshaller drops:
// a constraint's min_value:0 and a current value of 0.
func TestTransport_GetParam_EmitsZeroValues(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		if req.Kind != st2138.ComponentKindParam || req.Fqoid != "zero" {
			t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
		}
		param, err := st2138.NewParamInt32(0).
			WithName(st2138.PolyglotText{"en": "Zero"}).
			WithConstraint(st2138.NewConstraintInt32Range(0, 100, 1)).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param/zero", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")
	assertBodyContains(t, rec, `"oid":"zero"`)
	assertBodyContains(t, rec, `"min_value":0`)
	assertBodyContains(t, rec, `"int32_value":0`)
}

// TestTransport_GetParam_EmitsEmptyStringValue verifies that a current
// value of "" survives the empty-strip pass (it is detached and reattached).
func TestTransport_GetParam_EmitsEmptyStringValue(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		if req.Kind != st2138.ComponentKindParam || req.Fqoid != "empty" {
			t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
		}
		param, err := st2138.NewParamString("").
			WithName(st2138.PolyglotText{"en": "Empty"}).Build()
		if err != nil {
			t.Fatalf("expected no error for builder with valid value, got %v", err)
		}
		return st2138.ComponentResponseParam(req.Fqoid, &param), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param/empty", "")
	assertStatus(t, rec, http.StatusOK)
	assertBodyContains(t, rec, `"string_value":""`)
}

func TestTransport_GetComponent_Kinds(t *testing.T) {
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
		kind    st2138.ComponentKind
		oid     string
		path    string
		respond st2138.ComponentResponse
		want    string
	}{
		{st2138.ComponentKindParam, "parent/child", "/st2138-api/v1/0/component/PARAM/parent/child", st2138.ComponentResponseParam("parent/child", &param), `"oid":"parent/child"`},
		{st2138.ComponentKindConstraint, "range", "/st2138-api/v1/0/component/CONSTRAINT/range", st2138.ComponentResponseConstraint("range", &constraint), `"min_value":0`},
		{st2138.ComponentKindMenu, "status/main", "/st2138-api/v1/0/component/MENU/status/main", st2138.ComponentResponseMenu("status/main", &menu), `"menu"`},
		{st2138.ComponentKindCommand, "reset", "/st2138-api/v1/0/component/COMMAND/reset", st2138.ComponentResponseCommand("reset", &command), `"command"`},
		{st2138.ComponentKindLanguagePack, "es", "/st2138-api/v1/0/component/LANGUAGE_PACK/es", st2138.ComponentResponseLanguagePack("es", "Spanish", map[string]string{"greeting": "Hola"}), `"language":"es"`},
	}

	for _, tt := range tests {
		t.Run(tt.kind.String(), func(t *testing.T) {
			transport, runtime := makeTestTransport(t)
			runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
				if req.Kind != tt.kind || req.Fqoid != tt.oid {
					t.Errorf("unexpected args fqoid=%q kind=%v", req.Fqoid, req.Kind)
				}
				return tt.respond, catena.StatusWithCode(catena.StatusCodeOk, "")
			}

			rec := makeRequest(t, transport, http.MethodGet, tt.path, "")
			assertStatus(t, rec, http.StatusOK)
			assertContentType(t, rec, "application/json")
			assertBodyContains(t, rec, tt.want)
		})
	}
}

func TestTransport_GetComponent_InvalidKind(t *testing.T) {
	for _, path := range []string{
		"/st2138-api/v1/0/component/UNUSED/brightness",
		"/st2138-api/v1/0/component/param/brightness",
		"/st2138-api/v1/0/component/NOPE/brightness",
	} {
		t.Run(path, func(t *testing.T) {
			transport := NewTransport(config.RestOptions{Port: 8080, WriteTimeout: 1 * time.Second, MaxBodyBytes: -1, MaxAssetBodyBytes: -1})
			srv, err := catena.NewServer(config.ServerOptions{})
			if err != nil {
				t.Fatalf("NewServer() failed: %v", err)
			}
			transport.runtime = srv.(catena.ServerRuntime)
			srv.RegisterGetComponentHandler(0, func(catena.HandlerContext, catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
				t.Error("handler must not run")
				return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeOk, "")
			})
			rec := makeRequest(t, transport, http.MethodGet, path, "")
			assertStatus(t, rec, ToHTTPStatus(catena.StatusCodeInvalidArgument))
		})
	}
}

func TestTransport_GetComponent_MissingOid(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/component/PARAM", "")
	assertStatus(t, rec, http.StatusBadRequest)
}

func TestTransport_GetComponent_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/component/PARAM/brightness", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
}

func TestTransport_GetComponent_HandlerError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeNotFound, "component not found")
	}
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/component/MENU/missing", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_GetComponent_NilResponse(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.GetComponentFn = func(ctx catena.TransportContext, req catena.GetComponentRequest) (st2138.ComponentResponse, catena.StatusResult) {
		return st2138.ComponentResponse{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/component/PARAM/brightness", "")
	assertStatus(t, rec, http.StatusInternalServerError)
}

func TestTransport_SetValue_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		handlerCalled = true
		if len(req.Entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(req.Entries))
		}
		if v, ok := req.Entries[0].Value.(int32); !ok || v != 42 {
			t.Errorf("expected value int32(42), got %v (%T)", req.Entries[0].Value, req.Entries[0].Value)
		}
		if req.Entries[0].Fqoid != "brightness" {
			t.Errorf("expected fqoid 'brightness', got %s", req.Entries[0].Fqoid)
		}
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/value/brightness", `{"int32_value": 42}`)
	assertStatus(t, rec, http.StatusNoContent)
	if !handlerCalled {
		t.Error("registered handler was not called")
	}
}

func TestTransport_SetValue_InvalidContentType(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		handlerCalled = true
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	rec := makeRequestWithHeaders(t, transport, http.MethodPut, "/st2138-api/v1/0/value/brightness",
		`{"int32_value": 42}`, map[string]string{"Content-Type": "text/plain"})
	assertStatus(t, rec, http.StatusUnsupportedMediaType)
	const expectedErrorMessage = "unsupported content type: text/plain, expected application/json"
	if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
		t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
	}
	if handlerCalled {
		t.Error("registered handler should not have been called")
	}
}

func TestTransport_SetValues_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	var got []catena.SetValueEntry
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		got = req.Entries
		if req.Slot != 0 {
			t.Errorf("expected slot 0, got %d", req.Slot)
		}
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	body := `{"values":[{"oid":"ipv4","value":{"string_value":"192.168.1.1"}},{"oid":"brightness","value":{"int32_value":42}}]}`
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", body)
	assertStatus(t, rec, http.StatusNoContent)

	if len(got) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(got))
	}
	if got[0].Fqoid != "ipv4" {
		t.Errorf("expected entry[0] fqoid 'ipv4', got %s", got[0].Fqoid)
	}
	if v, ok := got[0].Value.(string); !ok || v != "192.168.1.1" {
		t.Errorf("expected entry[0] value '192.168.1.1', got %v (%T)", got[0].Value, got[0].Value)
	}
	if got[1].Fqoid != "brightness" {
		t.Errorf("expected entry[1] fqoid 'brightness', got %s", got[1].Fqoid)
	}
	if v, ok := got[1].Value.(int32); !ok || v != 42 {
		t.Errorf("expected entry[1] value int32(42), got %v (%T)", got[1].Value, got[1].Value)
	}
}

func TestTransport_SetValues_DeliversAllEntries(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	callCount := 0
	var got []catena.SetValueEntry
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		callCount++
		got = req.Entries
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	body := `{"values":[{"oid":"a","value":{"int32_value":1}},{"oid":"b","value":{"int32_value":2}}]}`
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", body)
	assertStatus(t, rec, http.StatusNoContent)
	if callCount != 1 {
		t.Errorf("expected handler called once, got %d", callCount)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 entries delivered to handler, got %d", len(got))
	}
}

func TestTransport_SetValues_InvalidContentType(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		handlerCalled = true
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	rec := makeRequestWithHeaders(t, transport, http.MethodPut, "/st2138-api/v1/0/values",
		`{"values":[]}`, map[string]string{"Content-Type": "text/plain"})
	assertStatus(t, rec, http.StatusUnsupportedMediaType)
	const expectedErrorMessage = "unsupported content type: text/plain, expected application/json"
	if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
		t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
	}
	if handlerCalled {
		t.Error("handler should not have been called")
	}
}

func TestTransport_SetValues_MalformedBody(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", `{"values": not-json}`)
	assertStatus(t, rec, http.StatusBadRequest)
	const expectedErrorMessage = "failed to unmarshal request body:"
	if errorMsg := assertHasError(t, rec); !strings.HasPrefix(errorMsg, expectedErrorMessage) {
		t.Errorf("expected error prefix %q, got %q", expectedErrorMessage, errorMsg)
	}
}

func TestTransport_SetValues_FromProtoError(t *testing.T) {
	transport, _ := makeTestTransport(t)
	body := `{"values":[{"oid":"param","value":{"struct_variant_value":{"variant_name":"test"}}}]}`
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", body)
	assertStatus(t, rec, http.StatusBadRequest)
	const expectedErrorMessage = "invalid value at index 0: failed to convert struct variant value: nil Value: invalid argument"
	if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
		t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
	}
}

func TestTransport_SetValues_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/values", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
}

func TestTransport_SetValues_HandlerError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeNotFound, "not found")
	}

	body := `{"values":[{"oid":"a","value":{"int32_value":1}}]}`
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", body)
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_ReadAsset_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	dp := st2138.DataPayload{
		Metadata: map[string]string{"content-type": "image/png"},
		Payload:  []byte("fake image"),
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		if req.Fqoid != "logo" {
			t.Errorf("expected fqoid 'logo', got %s", req.Fqoid)
		}
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/logo", "")
	assertStatus(t, rec, http.StatusOK)
}

// TestTransport_ReadAsset_AggregatesChunks verifies the unary asset route
// concatenates the embedded payload bytes of a multi-chunk stream into one
// response, keeping the first chunk's metadata.
func TestTransport_ReadAsset_AggregatesChunks(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		var assets []st2138.Asset
		for _, data := range [][]byte{[]byte("first-"), []byte("second-"), []byte("third")} {
			asset, _ := st2138.ToAsset(st2138.DataPayload{
				Metadata: map[string]string{"content-type": "text/plain"},
				Payload:  data,
			}, false)
			assets = append(assets, asset)
		}
		return assets, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/big.txt", "")
	assertStatus(t, rec, http.StatusOK)

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	payload, _ := result["payload"].(map[string]any)
	encoded, _ := payload["payload"].(string)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("payload is not valid base64: %v", err)
	}
	if got, want := string(decoded), "first-second-third"; got != want {
		t.Errorf("aggregated payload = %q, want %q", got, want)
	}
}

// TestTransport_ReadAsset_EmptyStream verifies a handler that reports success
// without sending any chunk is surfaced as an internal error on the unary route.
func TestTransport_ReadAsset_EmptyStream(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/logo", "")
	assertStatus(t, rec, http.StatusInternalServerError)
}

func TestTransport_AssetStream(t *testing.T) {
	t.Run("StreamRoute", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
			if req.Fqoid != "big.txt" {
				t.Errorf("expected fqoid 'big.txt', got %s", req.Fqoid)
			}
			var assets []st2138.Asset
			for _, data := range [][]byte{[]byte("first"), []byte("second")} {
				asset, _ := st2138.ToAsset(st2138.DataPayload{Payload: data}, false)
				assets = append(assets, asset)
			}
			return assets, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/big.txt/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		body := rec.Body.String()
		if dataCount := strings.Count(body, "data:"); dataCount != 2 {
			t.Errorf("expected 2 SSE data events, got %d\nbody:\n%s", dataCount, body)
		}
	})

	// If the handler errors before sending anything, the stream has not committed
	// a status yet, so the transport can still report the error as an HTTP status.
	t.Run("StreamErrorNoneSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "asset not found")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/missing/stream", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "asset not found") {
			t.Errorf("expected 'asset not found' message, got %q", err)
		}
	})

	// A mid-stream error is reported in-band as an SSE error event once chunks
	// have already been sent.
	t.Run("StreamErrorAfterSomeSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
			asset, _ := st2138.ToAsset(st2138.DataPayload{Payload: []byte("first")}, false)
			return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeInternal, "internal error")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/big.txt/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")
		body := rec.Body.String()
		if !strings.Contains(body, "event: error\n") {
			t.Errorf("expected an SSE error event, got body:\n%s", body)
		}
		if !strings.Contains(body, `"code":500`) {
			t.Errorf("expected the error event to carry status code 500, got body:\n%s", body)
		}
	})

	// A successful handler that streams nothing yields a well-formed empty event
	// stream (200), not an error.
	t.Run("StreamEmptyOk", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/asset/empty/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")
		if body := rec.Body.String(); strings.Contains(body, "data:") {
			t.Errorf("expected no data events, got %q", body)
		}
	})

	t.Run("MethodNotAllowed", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/big.txt/stream", "")
		assertStatus(t, rec, http.StatusMethodNotAllowed)
	})
}

func TestTransport_Asset_MethodNotAllowed(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	getCalled := false
	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		getCalled = true
		return []st2138.Asset{{}}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	// PATCH is not a supported asset method.
	rec := makeRequest(t, transport, http.MethodPatch, "/st2138-api/v1/0/asset/logo", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
	if getCalled {
		t.Error("registered GET handler should not have been called for PATCH")
	}
}

const assetRequestBody = `{"cachable":true,"payload":{"payload_encoding":"UNCOMPRESSED","payload":"ZmFrZSBpbWFnZQ=="}}`

func TestTransport_CreateAsset_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	var gotFqoid string
	var gotPayload []byte
	runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
		gotFqoid = req.Fqoid
		dp, res := st2138.FromAsset(req.Asset)
		if res != nil {
			t.Errorf("FromAsset error: %v", res)
		}
		gotPayload = dp.Payload
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", assetRequestBody)
	assertStatus(t, rec, http.StatusNoContent)
	if gotFqoid != "logo" {
		t.Errorf("expected fqoid 'logo', got %s", gotFqoid)
	}
	if string(gotPayload) != "fake image" {
		t.Errorf("expected payload 'fake image', got %q", string(gotPayload))
	}
}

func TestTransport_UpdateAsset_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	var gotFqoid string
	runtime.UpdateAssetFn = func(ctx catena.TransportContext, req catena.UpdateAssetRequest) catena.StatusResult {
		gotFqoid = req.Fqoid
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/asset/logo", assetRequestBody)
	assertStatus(t, rec, http.StatusNoContent)
	if gotFqoid != "logo" {
		t.Errorf("expected fqoid 'logo', got %s", gotFqoid)
	}
}

func TestTransport_DeleteAsset_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	var gotFqoid string
	runtime.DeleteAssetFn = func(ctx catena.TransportContext, req catena.DeleteAssetRequest) catena.StatusResult {
		gotFqoid = req.Fqoid
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodDelete, "/st2138-api/v1/0/asset/logo", "")
	assertStatus(t, rec, http.StatusNoContent)
	if gotFqoid != "logo" {
		t.Errorf("expected fqoid 'logo', got %s", gotFqoid)
	}
}

func TestTransport_DeleteAsset_NotFound(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.DeleteAssetFn = func(ctx catena.TransportContext, req catena.DeleteAssetRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeNotFound, "asset not found")
	}

	rec := makeRequest(t, transport, http.MethodDelete, "/st2138-api/v1/0/asset/missing", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_CreateAsset_InvalidBody(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
		handlerCalled = true
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", "{ not valid json")
	assertStatus(t, rec, http.StatusBadRequest)
	const expectedErrorMessage = "failed to unmarshal request body:"
	if errorMsg := assertHasError(t, rec); !strings.HasPrefix(errorMsg, expectedErrorMessage) {
		t.Errorf("expected error prefix %q, got %q", expectedErrorMessage, errorMsg)
	}
	if handlerCalled {
		t.Error("handler should not be called with invalid body")
	}
}

func TestTransport_UpdateAsset_MissingContentType(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.UpdateAssetFn = func(ctx catena.TransportContext, req catena.UpdateAssetRequest) catena.StatusResult {
		handlerCalled = true
		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	// No Content-Type header set.
	rec := makeRequestWithHeaders(t, transport, http.MethodPut, "/st2138-api/v1/0/asset/logo", assetRequestBody, nil)
	assertStatus(t, rec, http.StatusBadRequest)
	const expectedErrorMessage = "missing Content-Type header"
	if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
		t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
	}
	if handlerCalled {
		t.Error("handler should not be called without Content-Type")
	}
}

func TestTransport_ExecuteCommand(t *testing.T) {
	t.Run("Route", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		handlerCalled := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			if req.CommandFqoid != "reboot" {
				t.Errorf("expected commandFqoid 'reboot', got %s", req.CommandFqoid)
			}
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/reboot", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "application/json")
		response := parseJSONBody(t, rec)
		if _, ok := response["no_response"]; !ok {
			t.Errorf("expected no_response in CommandResponse, got %v", response)
		}
		if !handlerCalled {
			t.Error("registered handler was not called")
		}
	})

	t.Run("WithPayload", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		handlerCalled := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			if req.Payload == nil {
				t.Error("expected payload to be non-nil")
			}
			val, _ := st2138.ToValue(req.Payload)
			return []st2138.CommandResponse{st2138.CommandValue(val)}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", `{"string_value": "test"}`)
		assertStatus(t, rec, http.StatusOK)
		response := parseJSONBody(t, rec)
		if _, ok := response["response"]; !ok {
			t.Errorf("expected response field in CommandResponse, got %v", response)
		}
		if !handlerCalled {
			t.Error("registered handler was not called")
		}
	})

	t.Run("MethodNotAllowed", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		handlerCalled := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/command/reboot", "")
		assertStatus(t, rec, http.StatusMethodNotAllowed)
		if handlerCalled {
			t.Error("registered handler was not called")
		}
	})

	t.Run("NoCommand", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/", "")
		assertStatus(t, rec, http.StatusBadRequest)
		assertBodyContains(t, rec, "command FQOID is required")
	})

	// commands can't be nested in any way
	t.Run("NestedCommand", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/invalid/nested/command", "")
		assertStatus(t, rec, http.StatusNotFound)
		assertBodyContains(t, rec, "unknown command endpoint")
	})

	// the only valid string after /command/oid/ is 'stream'
	t.Run("NotStream", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/oid/not-stream", "")
		assertStatus(t, rec, http.StatusNotFound)
		assertBodyContains(t, rec, "unknown command endpoint")
	})

	t.Run("PayloadHandling", func(t *testing.T) {
		tests := []struct {
			name      string
			body      string
			expectNil bool
		}{
			{"no payload", "", true},
			{"with payload", `{"int32_value": 42}`, false},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				transport, runtime := makeTestTransport(t)
				var receivedPayload any
				runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
					receivedPayload = req.Payload
					return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}

				makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/test", tt.body)

				if tt.expectNil && receivedPayload != nil {
					t.Errorf("expected nil payload, got %v", receivedPayload)
				} else if !tt.expectNil && receivedPayload == nil {
					t.Error("expected non-nil payload")
				}
			})
		}
	})

	// An empty body is a valid command invocation ("no value" per ST 2138). It
	// must not require a Content-Type and must reach the handler with a nil
	// payload, mirroring the gRPC path.
	t.Run("EmptyBodyIsNilPayload", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		called := false
		receivedPayload := any("sentinel")
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			called = true
			receivedPayload = req.Payload
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/test", "")
		assertStatus(t, rec, http.StatusOK)
		if !called {
			t.Fatal("expected command handler to be invoked for an empty body")
		}
		if receivedPayload != nil {
			t.Errorf("expected nil payload for empty body, got %v", receivedPayload)
		}
	})

	// Regression test: a request with an unknown body length reports
	// ContentLength == -1 (e.g. chunked transfer encoding from a real server).
	// The payload must still be read and parsed rather than silently dropped,
	// so the handler must not gate parsing on Content-Length.
	t.Run("UnknownContentLengthBodyIsParsed", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		var receivedPayload any
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			receivedPayload = req.Payload
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		req := httptest.NewRequest(http.MethodPost, "/st2138-api/v1/0/command/test", strings.NewReader(`{"int32_value": 42}`))
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = -1 // unknown length, as a real chunked request would report
		rec := httptest.NewRecorder()
		transport.mux.ServeHTTP(rec, req)

		assertStatus(t, rec, http.StatusOK)
		if v, ok := receivedPayload.(int32); !ok || v != 42 {
			t.Errorf("expected unknown-length body to be parsed into payload 42, got %v (%T)", receivedPayload, receivedPayload)
		}
	})

	// A body that fails mid-read should surface as an invalid-argument error
	// rather than being treated as an empty body.
	t.Run("BodyReadError", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		req := httptest.NewRequest(http.MethodPost, "/st2138-api/v1/0/command/test", errReader{})
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		transport.mux.ServeHTTP(rec, req)
		assertStatus(t, rec, http.StatusBadRequest)
		const expectedErrorMessage = "failed to read command payload: simulated read error"
		if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
			t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
		}
	})

	t.Run("InvalidJSON", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/test", `{invalid json}`)
		assertStatus(t, rec, http.StatusBadRequest)
		const expectedErrorMessage = "failed to unmarshal request body:"
		if errorMsg := assertHasError(t, rec); !strings.HasPrefix(errorMsg, expectedErrorMessage) {
			t.Errorf("expected error prefix %q, got %q", expectedErrorMessage, errorMsg)
		}
	})

	t.Run("FromProtoError", func(t *testing.T) {
		transport, _ := makeTestTransport(t)
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/exec",
			`{"struct_variant_value": {"variant_name": "test"}}`)
		assertStatus(t, rec, http.StatusBadRequest)
	})

	t.Run("ResponseValue", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			val, _ := st2138.ToValue("command executed")
			return []st2138.CommandResponse{st2138.CommandValue(val)}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/run", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "application/json")

		response := parseJSONBody(t, rec)
		resp, ok := response["response"]
		if !ok {
			t.Fatalf("expected 'response' field in CommandResponse, got %v", response)
		}
		respMap, ok := resp.(map[string]any)
		if !ok {
			t.Fatalf("expected response to be an object, got %T", resp)
		}
		if respMap["string_value"] != "command executed" {
			t.Errorf("expected string_value 'command executed', got %v", respMap["string_value"])
		}
	})

	t.Run("ExceptionResponse", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			return []st2138.CommandResponse{st2138.CommandException(
				"InvalidCommand",
				"Command not found: "+req.CommandFqoid,
				st2138.PolyglotText{"en": "Command not found"}),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/bad_cmd", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "application/json")

		response := parseJSONBody(t, rec)
		exc, ok := response["exception"]
		if !ok {
			t.Fatalf("expected 'exception' field in CommandResponse, got %v", response)
		}
		excMap, ok := exc.(map[string]any)
		if !ok {
			t.Fatalf("expected exception to be an object, got %T", exc)
		}
		if excMap["type"] != "InvalidCommand" {
			t.Errorf("expected exception type 'InvalidCommand', got %v", excMap["type"])
		}
		if excMap["details"] != "Command not found: bad_cmd" {
			t.Errorf("expected exception details, got %v", excMap["details"])
		}
		errMsg, ok := excMap["error_message"].(map[string]any)
		if !ok {
			t.Fatalf("expected error_message to be an object, got %T", excMap["error_message"])
		}
		displayStrings, ok := errMsg["display_strings"].(map[string]any)
		if !ok {
			t.Fatalf("expected display_strings in error_message, got %T", errMsg["display_strings"])
		}
		if displayStrings["en"] != "Command not found" {
			t.Errorf("expected en display string 'Command not found', got %v", displayStrings["en"])
		}
	})

	t.Run("HandlerError", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "command not found")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/missing", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "command not found") {
			t.Errorf("expected 'command not found' message, got %q", err)
		}
	})

	// The transport's only respond responsibility is parsing the flag from the
	// URL and passing it to the handler. Discarding responses when respond=false
	// is the server's job (see TestServer_InvokeExecuteCommandHandler), so these
	// cases only assert the value the handler received.
	t.Run("RespondFlagFromURL", func(t *testing.T) {
		cases := []struct {
			name  string
			query string
			want  bool
		}{
			{name: "absent defaults to false", query: "", want: false},
			{name: "respond=true", query: "?respond=true", want: true},
			{name: "respond=false", query: "?respond=false", want: false},
			{name: "other value stays false", query: "?respond=nope", want: false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				transport, runtime := makeTestTransport(t)
				handlerCalled := false
				runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
					handlerCalled = true
					if req.Respond != tc.want {
						t.Errorf("handler received respond=%v, want %v", req.Respond, tc.want)
					}
					return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
				}

				rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/run"+tc.query, "")
				assertStatus(t, rec, http.StatusOK)
				if !handlerCalled {
					t.Error("registered handler was not called")
				}
			})
		}
	})

	t.Run("StreamRoute", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		gotRespond := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			gotRespond = req.Respond
			if req.CommandFqoid != "run" {
				t.Errorf("expected commandFqoid 'run', got %s", req.CommandFqoid)
			}
			v1, _ := st2138.ToValue(int32(1))
			v2, _ := st2138.ToValue(int32(2))
			return []st2138.CommandResponse{
				st2138.CommandValue(v1),
				st2138.CommandValue(v2),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/run/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		if gotRespond {
			t.Error("expected respond=false by default for a stream request")
		}
		if dataCount := strings.Count(rec.Body.String(), "data:"); dataCount != 2 {
			t.Errorf("expected 2 SSE data events, got %d\nbody:\n%s", dataCount, rec.Body.String())
		}
	})

	// If the handler errors before sending anything, the stream has not committed
	// a status yet, so the transport can still report the error as an HTTP status.
	t.Run("StreamErrorNoneSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "command not found")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/missing/stream", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "command not found") {
			t.Errorf("expected 'command not found' message, got %q", err)
		}
	})

	// Exercise the case where the handler sends results but then returns error
	t.Run("StreamErrorAfterSomeSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			v1, _ := st2138.ToValue(int32(1))
			v2, _ := st2138.ToValue(int32(2))
			return []st2138.CommandResponse{
				st2138.CommandValue(v1),
				st2138.CommandValue(v2),
			}, catena.StatusWithCode(catena.StatusCodeInternal, "internal error")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/run/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")
		body := rec.Body.String()
		if dataCount := strings.Count(body, "data:"); dataCount != 3 {
			t.Errorf("expected 3 SSE data events, got %d\nbody:\n%s", dataCount, body)
		}
		if !strings.Contains(body, `"int32_value":1`) || !strings.Contains(body, `"int32_value":2`) {
			t.Errorf("expected SSE data events with int32 values, got %s", body)
		}
		if !strings.Contains(body, "event: error\n") {
			t.Errorf("expected an SSE error event, got body:\n%s", body)
		}
		if !strings.Contains(body, `"code":500`) {
			t.Errorf("expected the error event to carry status code 500, got body:\n%s", body)
		}
		if !strings.Contains(body, "internal error") {
			t.Errorf("expected the dev-mode error message in the error event, got body:\n%s", body)
		}
	})

	// A successful handler that streams nothing yields a well-formed empty event
	// stream (200), not an error.
	t.Run("StreamEmptyOk", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/run/stream", "")
		assertStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Errorf("expected Content-Type 'text/event-stream', got %q", ct)
		}
		if body := rec.Body.String(); strings.Contains(body, "data:") {
			t.Errorf("expected no data events, got %q", body)
		}
	})
}

func TestTransport_Health_Route(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/health", "")
	assertStatus(t, rec, http.StatusOK)

	// assert empty body
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body, got %q", rec.Body.String())
	}
}

func TestTransport_Health_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/health", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
}

func TestTransport_Connect_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	// push an update to the connection
	connection.Updates <- &protos.PushUpdates{
		Kind: &protos.PushUpdates_SlotsAdded{
			SlotsAdded: &protos.SlotList{
				Slots: []uint32{0, 1},
			},
		},
	}

	rec, cancel := setupSSEConnection(t, transport)
	cleanupSSE(cancel)

	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "text/event-stream")
	assertHeader(t, rec, "Cache-Control", "no-cache")

	body := rec.Body.String()
	if !strings.Contains(body, "data:") {
		t.Error("expected SSE data in response body")
	}
	if !strings.Contains(body, "slots_added") {
		t.Error("expected initial slots_added in response body")
	}
	if !strings.Contains(body, "\"slots\"") {
		t.Error("expected initial event in proto format with nested \"slots\" (SlotList)")
	}
	lines := strings.Split(body, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "data: ") {
			var payload map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload); err != nil {
				t.Errorf("initial SSE data must be valid JSON: %v", err)
				break
			}
			slotsAdded, ok := payload["slots_added"].(map[string]any)
			if !ok {
				t.Error("expected slots_added object (SlotList) in initial event")
				break
			}
			slots, ok := slotsAdded["slots"].([]any)
			if !ok || len(slots) != 2 {
				t.Errorf("expected slots_added.slots to be array of 2 slots, got %T %v", slotsAdded["slots"], slotsAdded["slots"])
			}
			break
		}
	}
}

func TestTransport_Connect_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/connect", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
	errMsg := assertHasError(t, rec)
	if !strings.Contains(errMsg, "GET") {
		t.Errorf("expected error to mention GET, got %s", errMsg)
	}
}

func TestTransport_GetPopulatedSlots_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.Slots = []uint16{0, 1, 5}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/devices", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")

	response := parseJSONBody(t, rec)
	slotsRaw, ok := response["slots"].([]any)
	if !ok {
		t.Fatalf("expected 'slots' field in JSON response, got %v", response)
	}

	// Verify the slots contain the expected values
	expectedSlots := []uint32{0, 1, 5}
	if len(slotsRaw) != len(expectedSlots) {
		t.Fatalf("expected %d slots, got %d", len(expectedSlots), len(slotsRaw))
	}

	for i, slotRaw := range slotsRaw {
		slot, ok := slotRaw.(float64) // JSON numbers are float64
		if !ok {
			t.Errorf("slot[%d]: expected number, got %T", i, slotRaw)
			continue
		}
		if uint32(slot) != expectedSlots[i] {
			t.Errorf("slot[%d]: expected %d, got %d", i, expectedSlots[i], uint32(slot))
		}
	}
}

func TestTransport_GetPopulatedSlots_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/devices", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
	errMsg := assertHasError(t, rec)
	if !strings.Contains(errMsg, "GET") {
		t.Errorf("expected error to mention GET, got %s", errMsg)
	}
}

func TestTransport_GetPopulatedSlots_EmptySlots(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/devices", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")

	response := parseJSONBody(t, rec)
	slotsRaw, ok := response["slots"].([]any)
	if !ok {
		t.Fatalf("expected 'slots' field in JSON response, got %v", response)
	}

	if len(slotsRaw) != 0 {
		t.Errorf("expected 0 slots, got %d", len(slotsRaw))
	}
}

func TestTransport_GetPopulatedSlots_RuntimeError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.GetSlotsFn = func(ctx catena.TransportContext) ([]uint16, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodePermissionDenied, "no slot access")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/devices", "")

	assertStatus(t, rec, http.StatusForbidden)
	errMsg := assertHasError(t, rec)
	if errMsg != "no slot access" && errMsg != "Forbidden" {
		t.Errorf("expected propagated access error, got %q", errMsg)
	}
}

// The access route serves two operations: GET is RefreshToken, and POST is the unimplemented RevokeAcces endpoint
func TestTransport_HandleAccess(t *testing.T) {
	const path = "/st2138-api/v1/access"

	t.Run("GET routes to refresh token", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		called := false
		runtime.RefreshTokenFn = func(catena.TransportContext, string) (catena.RefreshTokenResult, catena.StatusResult) {
			called = true
			return catena.RefreshTokenResult{Connected: true, Expiry: 42}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, path, "")

		if !called {
			t.Fatal("expected RefreshToken to be called for GET")
		}
		assertStatus(t, rec, http.StatusOK)
	})

	t.Run("POST returns not implemented", func(t *testing.T) {
		transport, _ := makeTestTransport(t)

		rec := makeRequest(t, transport, http.MethodPost, path, "")

		assertStatus(t, rec, http.StatusNotImplemented)
		errMsg := assertHasError(t, rec)
		if !strings.Contains(errMsg, "RevokeAccess not implemented") {
			t.Errorf("expected error to mention RevokeAccess, got %q", errMsg)
		}
	})

	t.Run("other methods are not allowed", func(t *testing.T) {
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
			t.Run(method, func(t *testing.T) {
				transport, _ := makeTestTransport(t)

				rec := makeRequest(t, transport, method, path, "")

				assertStatus(t, rec, http.StatusMethodNotAllowed)
				errMsg := assertHasError(t, rec)
				if !strings.Contains(errMsg, "GET and POST") {
					t.Errorf("expected error to mention GET and POST, got %q", errMsg)
				}
			})
		}
	})
}

// sseBroadcastWriter extends sseStartedWriter with a signal that fires once the
// response body contains needle. The check runs inside Flush, which the handler
// goroutine calls right after each write, so the recorder is never read from
// another goroutine while the handler is still writing to it.
type sseBroadcastWriter struct {
	*sseStartedWriter
	needle    string
	delivered chan struct{}
	once      sync.Once
}

func newSSEBroadcastWriter(needle string) *sseBroadcastWriter {
	return &sseBroadcastWriter{
		sseStartedWriter: &sseStartedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{})},
		needle:           needle,
		delivered:        make(chan struct{}),
	}
}

func (w *sseBroadcastWriter) Flush() {
	w.sseStartedWriter.Flush()
	if strings.Contains(w.Body.String(), w.needle) {
		w.once.Do(func() { close(w.delivered) })
	}
}

func TestTransport_HandleRefreshToken(t *testing.T) {
	const path = "/st2138-api/v1/access"

	// newTransportWithServer returns a REST transport with a real catena server
	// behind it instead of the stub runtime.
	newTransportWithServer := func(t *testing.T, serverOpts catena.ServerOptions) (*Transport, catena.Server) {
		t.Helper()

		transport := NewTransport(config.RestOptions{Port: 8080})

		built, err := catena.NewServer(serverOpts)
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		runtime, ok := built.(catena.ServerRuntime)
		if !ok {
			t.Fatal("server does not implement ServerRuntime")
		}
		transport.runtime = runtime
		t.Cleanup(func() { built.Shutdown(context.Background()) })

		return transport, built
	}

	t.Run("success", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		var gotReason, gotToken string
		runtime.RefreshTokenFn = func(ctx catena.TransportContext, reason string) (catena.RefreshTokenResult, catena.StatusResult) {
			gotReason = reason
			gotToken = ctx.AccessToken
			return catena.RefreshTokenResult{Connected: true, Expiry: 12345}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequestWithHeaders(t, transport, http.MethodGet, path+"?reason=expiring", "", map[string]string{"Authorization": "Bearer abc"})

		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "application/json")
		if gotReason != "expiring" {
			t.Errorf("expected reason %q, got %q", "expiring", gotReason)
		}
		if gotToken != "Bearer abc" {
			t.Errorf("expected access token %q, got %q", "Bearer abc", gotToken)
		}

		body := parseJSONBody(t, rec)
		if body["connected"] != true {
			t.Errorf("expected connected=true, got %v", body["connected"])
		}
		if body["exp"] != float64(12345) {
			t.Errorf("expected exp=12345, got %v", body["exp"])
		}
	})

	t.Run("success without reason", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.RefreshTokenFn = func(_ catena.TransportContext, reason string) (catena.RefreshTokenResult, catena.StatusResult) {
			if reason != "" {
				t.Errorf("expected empty reason, got %q", reason)
			}
			return catena.RefreshTokenResult{Connected: false}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, path, "")

		assertStatus(t, rec, http.StatusOK)
		body := parseJSONBody(t, rec)
		if body["connected"] != false {
			t.Errorf("expected connected=false, got %v", body["connected"])
		}
		if body["exp"] != float64(0) {
			t.Errorf("expected exp=0, got %v", body["exp"])
		}
	})

	t.Run("refresh token returns error", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.RefreshTokenFn = func(catena.TransportContext, string) (catena.RefreshTokenResult, catena.StatusResult) {
			return catena.RefreshTokenResult{}, catena.StatusWithCode(catena.StatusCodeUnauthenticated, "invalid access token")
		}

		rec := makeRequest(t, transport, http.MethodGet, path, "")

		assertStatus(t, rec, http.StatusUnauthorized)
		errMsg := assertHasError(t, rec)
		if errMsg != "invalid access token" {
			t.Errorf("expected propagated error, got %q", errMsg)
		}
		assertBodyNotContains(t, rec, "connected")
	})

	// The 200 header is already sent when the body write fails, so the handler
	// can only log the failure.
	t.Run("encode error is tolerated", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		runtime.RefreshTokenFn = func(catena.TransportContext, string) (catena.RefreshTokenResult, catena.StatusResult) {
			return catena.RefreshTokenResult{Connected: true, Expiry: 1}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := httptest.NewRecorder()
		w := &failWriter{ResponseWriter: rec, failOnWrite: true}
		req := httptest.NewRequest(http.MethodGet, path, nil)

		transport.handleRefreshToken(w, req)

		assertStatus(t, rec, http.StatusOK)
		if rec.Body.Len() != 0 {
			t.Errorf("expected empty body after write failure, got %q", rec.Body.String())
		}
	})

	// With authorization disabled the server validates that no token and no stream ever expires
	// so a refresh always reports connected with no expiry. It must never report connected false,
	// which would make a compliant client reconnect in a loop.
	t.Run("authorization disabled reports connected with no expiry", func(t *testing.T) {
		transport, _ := newTransportWithServer(t, catena.ServerOptions{AuthzEnabled: false})

		t.Run("no token", func(t *testing.T) {
			rec := makeRequestWithHeaders(t, transport, http.MethodGet, path, "", nil)

			assertStatus(t, rec, http.StatusOK)
			assertContentType(t, rec, "application/json")
			body := parseJSONBody(t, rec)
			if body["connected"] != true {
				t.Errorf("expected connected=true, got %v", body["connected"])
			}
			if body["exp"] != float64(0) {
				t.Errorf("expected exp=0, got %v", body["exp"])
			}
		})

		t.Run("invalid token", func(t *testing.T) {
			rec := makeRequestWithHeaders(t, transport, http.MethodGet, path, "", map[string]string{"Authorization": "Bearer not-a-jwt"})

			assertStatus(t, rec, http.StatusOK)
			assertContentType(t, rec, "application/json")
			body := parseJSONBody(t, rec)
			if body["connected"] != true {
				t.Errorf("expected connected=true, got %v", body["connected"])
			}
			if body["exp"] != float64(0) {
				t.Errorf("expected exp=0, got %v", body["exp"])
			}
		})
	})

	// Runs the real server behind the REST transport. Two SSE streams share a
	// short-lived token; only stream A is refreshed, through the real access route
	// so the mux and handleAccess are exercised. Stream B must end with a
	// token-expired error while stream A survives past the original expiry and
	// still receives broadcasts.
	//
	// This test is meant to be run with -race, from the sdks/go directory:
	// go test -race -count=1 -v -run 'TestTransport_HandleRefreshToken/extends_stream_while_unrefreshed_stream_expires' ./pkg/transports/rest/
	t.Run("extends stream while unrefreshed stream expires", func(t *testing.T) {
		// Dev mode keeps the "JWS token expired" text in the SSE error event, which
		// production mode would replace with a generic message.
		transport, built := newTransportWithServer(t, catena.ServerOptions{
			AuthzEnabled: true,
			IsDev:        true,
			JwtOptions: catena.JwtValidationOptions{
				InsecureSkipSignatureValidation: true,
			},
		})

		// The JWT library truncates exp to whole seconds by default, which would
		// make a sub-second expiry round to already expired. Keeping millisecond precision.
		prevPrecision := jwt.TimePrecision
		jwt.TimePrecision = time.Millisecond
		t.Cleanup(func() { jwt.TimePrecision = prevPrecision })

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

		const oid = "refresh/after-expiry"
		const origLifetime = 300 * time.Millisecond
		origExp := time.Now().Add(origLifetime)

		type stream struct {
			rec    *sseBroadcastWriter
			cancel context.CancelFunc
			done   chan struct{}
		}

		openStream := func(sid string) *stream {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			s := &stream{rec: newSSEBroadcastWriter(oid), cancel: cancel, done: make(chan struct{})}
			req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/connect", nil).WithContext(ctx)
			req.Header.Set("Authorization", tokenString(sid, origExp))
			go func() {
				transport.handleConnect(s.rec, req)
				close(s.done)
			}()
			select {
			case <-s.rec.started:
			case <-s.done:
				t.Fatalf("stream %s rejected before the SSE stream opened: status=%d body=%q", sid, s.rec.Code, s.rec.Body.String())
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for stream %s to open", sid)
			}
			return s
		}

		streamA := openStream("sid-a")
		streamB := openStream("sid-b")

		newExp := time.Now().Add(time.Hour)
		rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/access?reason=extend+stream+A", "", map[string]string{
			"Authorization": tokenString("sid-a", newExp),
		})
		assertStatus(t, rec, http.StatusOK)
		body := parseJSONBody(t, rec)
		if body["connected"] != true {
			t.Errorf("expected connected=true, got %v", body["connected"])
		}
		if body["exp"] != float64(newExp.Unix()) {
			t.Errorf("expected exp=%d, got %v", newExp.Unix(), body["exp"])
		}

		// Stream B is never refreshed, so it must end with a token-expired error.
		select {
		case <-streamB.done:
		case <-time.After(6 * time.Second):
			t.Fatal("timed out waiting for stream B to expire")
		}
		bodyB := streamB.rec.Body.String()
		if !strings.Contains(bodyB, "event: error\n") {
			t.Errorf("expected stream B to end with an SSE error event, got %q", bodyB)
		}
		if !strings.Contains(bodyB, "JWS token expired") {
			t.Errorf("expected stream B token-expired message, got %q", bodyB)
		}

		// Stream B has expired, so the clock is past the original expiry. Stream A
		// must still be running.
		select {
		case <-streamA.done:
			t.Fatalf("stream A ended after its original token expired: %q", streamA.rec.Body.String())
		default:
		}

		built.BroadcastUpdate(0, oid, int32(42), st2138.ScopeMon)

		select {
		case <-streamA.rec.delivered:
		case <-streamA.done:
			t.Fatal("stream A ended before receiving the broadcast")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for stream A to receive the broadcast")
		}

		// Reading the recorder while the handler is writing to it is a data race, so
		// disconnect the client and wait for the handler to return first.
		streamA.cancel()
		select {
		case <-streamA.done:
		case <-time.After(2 * time.Second):
			t.Fatal("stream A did not return after the client disconnected")
		}
		bodyA := streamA.rec.Body.String()
		if !strings.Contains(bodyA, oid) {
			t.Errorf("expected stream A body to contain the broadcast %q, got %q", oid, bodyA)
		}
		if strings.Contains(bodyA, "event: error") {
			t.Errorf("expected stream A to have no error event, got %q", bodyA)
		}
	})
}

func TestTransport_Fallback_Route(t *testing.T) {
	handlerCalled := false
	transport := NewTransport(config.RestOptions{
		Port: 8080,
		Fallback: func(w http.ResponseWriter, r *http.Request) {
			handlerCalled = true
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte("custom body"))
		},
	})
	stubRuntime := transporttest.MakeStubServerRuntime(t)
	stubRuntime.Dev = true
	transport.runtime = stubRuntime

	rec := makeRequest(t, transport, http.MethodGet, "/unknown/path", "")
	assertStatus(t, rec, http.StatusTeapot)
	if !handlerCalled {
		t.Error("registered handler should have been called, but was not")
	}
	if body := rec.Body.String(); body != "custom body" {
		t.Errorf("expected fallback body %q, got %q", "custom body", body)
	}
}

func TestTransport_NestedValuePath(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.GetValueFn = func(ctx catena.TransportContext, req catena.GetValueRequest) (st2138.Value, catena.StatusResult) {
		if req.Fqoid != "nested/path/to/param" {
			t.Errorf("expected fqoid 'nested/path/to/param', got %s", req.Fqoid)
		}
		value, _ := st2138.ToValue(int32(1))
		return catena.Reply(value)
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/value/nested/path/to/param", "")
	assertStatus(t, rec, http.StatusOK)
}

func TestTransport_UnknownEndpoint(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/unknown", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_InvalidPath(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/kjhgjnghf", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_InvalidPathNoSlash(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_NegativeSlot(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/-1", "")
	assertStatus(t, rec, http.StatusBadRequest)
}

func TestWriteHTTPResult_Error(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{
		Code:  catena.StatusCodeNotFound,
		Error: "test error message",
	}
	transport, _ := makeTestTransport(t)
	transport.writeHTTPResult(rec, result, st2138.Value{})

	errMsg := assertHasError(t, rec)
	if errMsg != "test error message" {
		t.Errorf("expected error message 'test error message', got %s", errMsg)
	}
}

func TestWriteHTTPStatusResult(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{Code: catena.StatusCodeOk}
	transport, _ := makeTestTransport(t)
	transport.writeHTTPStatusResult(rec, result)
	assertStatus(t, rec, http.StatusOK)
}

func TestWriteHTTPStatusResultNoBody_SuccessIs204(t *testing.T) {
	rec := httptest.NewRecorder()
	transport, _ := makeTestTransport(t)
	transport.writeHTTPStatusResultNoBody(rec, catena.StatusResult{Code: catena.StatusCodeOk})
	assertStatus(t, rec, http.StatusNoContent)
	if rec.Body.Len() != 0 {
		t.Errorf("expected empty body for 204, got %d bytes", rec.Body.Len())
	}
}

func TestWriteHTTPStatusResultNoBody_ErrorPreservesMapping(t *testing.T) {
	rec := httptest.NewRecorder()
	transport, _ := makeTestTransport(t)
	transport.writeHTTPStatusResultNoBody(rec, catena.StatusResult{
		Code:  catena.StatusCodeNotFound,
		Error: "missing",
	})
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_ErrorMessages_DevVsProd(t *testing.T) {
	tests := []struct {
		name     string
		isDev    bool
		expected string
	}{
		{"dev mode shows details", true, "detailed error"},
		{"prod mode hides details", false, "Not Found"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport, runtime := makeTestTransport(t)
			runtime.Dev = tt.isDev

			rec := httptest.NewRecorder()
			result := catena.StatusResult{Code: catena.StatusCodeNotFound, Error: "detailed error"}
			transport.writeHTTPResult(rec, result, st2138.Value{})

			assertBodyContains(t, rec, tt.expected)
		})
	}
}

func TestWriteFunctions_NilValues(t *testing.T) {
	tr := NewTransport(config.RestOptions{})
	tests := []struct {
		name           string
		fn             func(http.ResponseWriter)
		expectedStatus int
	}{
		{"nil value", func(w http.ResponseWriter) { tr.writeValueResult(w, st2138.Value{}, http.StatusOK) }, http.StatusOK},
		{"nil device", func(w http.ResponseWriter) { tr.writeDeviceResult(w, st2138.Device{}, http.StatusOK) }, http.StatusOK},
		{"nil asset", func(w http.ResponseWriter) { tr.writeAssetResult(w, st2138.Asset{}, http.StatusOK) }, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.fn(rec)
			assertStatus(t, rec, tt.expectedStatus)
		})
	}
}

func TestSetValue_FromProtoError(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/value/param",
		`{"struct_variant_value": {"variant_name": "test"}}`)
	if rec.Code == 0 {
		t.Error("expected a response code")
	}
}

func TestRouting_EdgeCases(t *testing.T) {
	transport, _ := makeTestTransport(t)

	tests := []struct {
		name string
		path string
	}{
		{"short path", "/st2138-api/"},
		{"invalid slot", "/st2138-api/v1/99999"},
		{"unknown endpoint", "/st2138-api/v1/0/unknown/test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := makeRequest(t, transport, http.MethodGet, tt.path, "")
			assertHasError(t, rec)
		})
	}
}

func TestValueEndpoint_Methods(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
		return catena.StatusResult{Code: catena.StatusCodeOk}
	}

	tests := []struct {
		name   string
		method string
		body   string
	}{
		{"PUT with value", http.MethodPut, `{"int32_value": 100}`},
		{"invalid method", http.MethodPost, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			makeRequest(t, transport, tt.method, "/st2138-api/v1/0/value/test", tt.body)
		})
	}
}

func TestTransport_Connect_TooManyConnections(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.RegisterTransportConnFn = func(transport catena.Transport, ctx catena.TransportContext) (*catena.Connection, catena.StatusResult) {
		return nil, catena.StatusResult{Code: catena.StatusCodeResourceExhausted, Error: "connection rejected"}
	}

	_, cleanup1 := setupSSEConnection(t, transport)

	rec2 := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/connect", "")
	assertStatus(t, rec2, http.StatusTooManyRequests)
	errMsg := assertHasError(t, rec2)
	if errMsg != "connection rejected" && errMsg != "Too Many Requests" {
		t.Errorf("expected error \"connection rejected\" (dev) or \"Too Many Requests\" (prod), got %q", errMsg)
	}

	cleanup1()
}

func TestWriteResults_ValidData(t *testing.T) {
	tr := NewTransport(config.RestOptions{})
	device, err := st2138.NewDevice(0).Build()
	if err != nil {
		t.Fatalf("expected no error for builder with valid value, got %v", err)
	}
	rec := httptest.NewRecorder()
	tr.writeDeviceResult(rec, device, http.StatusOK)
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")

	asset, _ := st2138.ToAsset(st2138.DataPayload{Payload: []byte("data")}, false)
	rec = httptest.NewRecorder()
	tr.writeAssetResult(rec, asset, http.StatusOK)
	assertStatus(t, rec, http.StatusOK)
}

func TestDeviceEndpoint_WrongMethod(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0", "")
	assertHasError(t, rec)
}

func TestWriteHTTPStatusResult_WithError(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{Code: catena.StatusCodeInternal, Error: "error"}
	transport, _ := makeTestTransport(t)
	transport.writeHTTPStatusResult(rec, result)
	assertBodyContains(t, rec, "error")
}

func TestTransport_sendSSEEvent(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := httptest.NewRecorder()
	var w http.ResponseWriter = rec
	flusher := w.(http.Flusher)
	update := &protos.PushUpdates{
		Slot: 1,
		Kind: &protos.PushUpdates_Value{
			Value: &protos.PushUpdates_PushValue{
				Oid:   "test/param",
				Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: 42}},
			},
		},
	}

	err := transport.sendSSEEvent(rec, flusher, update)
	if err != nil {
		t.Fatalf("sendSSEEvent: %v", err)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "data: ") {
		t.Errorf("expected body to start with 'data: ', got %q", body)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.Split(body, "\n")[0], "data: ")), &decoded); err != nil {
		t.Fatalf("SSE data not valid JSON: %v", err)
	}
	if decoded["slot"] != float64(1) {
		t.Errorf("expected slot=1, got %v", decoded["slot"])
	}
	valueObj, ok := decoded["value"].(map[string]any)
	if !ok {
		t.Fatal("expected nested 'value' object in SSE payload")
	}
	if valueObj["oid"] != "test/param" {
		t.Errorf("expected oid=test/param, got %v", valueObj["oid"])
	}
}

func TestTransport_CORS_Preflight(t *testing.T) {
	const origin = "https://example.com"
	transport := NewTransport(config.RestOptions{
		Port:           8080,
		AllowedOrigins: []string{origin},
		CorsMaxAge:     10 * time.Minute,
	})
	runtime := transporttest.MakeStubServerRuntime(t)
	runtime.Dev = true
	transport.runtime = runtime
	runtime.ShutdownTransportConnsFn = func(ctx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	transport.port = 0
	err := transport.Start(context.Background(), runtime)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// figure out the actual port assigned by the OS if port was 0.
	port := transport.listener.Addr().(*net.TCPAddr).Port

	url := fmt.Sprintf("http://127.0.0.1:%d/st2138-api/v1", port)

	req, err := http.NewRequest(http.MethodOptions, url, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Origin", origin)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("expected status %d, got %d", http.StatusNoContent, resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != origin {
		t.Errorf("expected Access-Control-Allow-Origin %s, got %s", origin, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	if resp.Header.Get("Vary") != "Origin" {
		t.Errorf("expected Vary %s, got %s", "Origin", resp.Header.Get("Vary"))
	}
	if resp.Header.Get("Access-Control-Max-Age") != "600" {
		t.Errorf("expected Access-Control-Max-Age %s, got %s", "600", resp.Header.Get("Access-Control-Max-Age"))
	}
	if resp.Header.Get("Access-Control-Allow-Methods") != strings.Join(requiredMethods, ", ") {
		t.Errorf("expected Access-Control-Allow-Methods %s, got %s", requiredMethods, resp.Header.Get("Access-Control-Allow-Methods"))
	}
	if resp.Header.Get("Access-Control-Allow-Headers") != strings.Join(requiredHeaders, ", ") {
		t.Errorf("expected Access-Control-Allow-Headers %s, got %s", requiredHeaders, resp.Header.Get("Access-Control-Allow-Headers"))
	}
	if values := resp.Header.Values("Access-Control-Allow-Credentials"); len(values) != 0 {
		t.Errorf("expected header Access-Control-Allow-Credentials not to be present")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	transport.Shutdown(ctx)
}

func TestTransport_Start(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.ShutdownTransportConnsFn = func(ctx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	transport.port = 0
	err := transport.Start(context.Background(), runtime)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// figure out the actual port assigned by the OS if port was 0.
	port := transport.listener.Addr().(*net.TCPAddr).Port

	url := fmt.Sprintf("http://127.0.0.1:%d/st2138-api/v1", port)
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected status %d, got %d", http.StatusNotFound, resp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	transport.Shutdown(ctx)
}

func TestTransport_Start_BindError(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	// Occupy a port so the transport's synchronous bind fails with
	// "address already in use".
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	transport.port = port
	err = transport.Start(context.Background(), runtime)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		transport.Shutdown(ctx)
		t.Fatal("expected Start to return a bind error, got nil")
	}
}

func TestTransport_Shutdown_NotStarted(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.ShutdownTransportConnsFn = func(ctx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := transport.Shutdown(ctx)
	if err != nil {
		t.Errorf("Shutdown not started: %v", err)
	}
}

func TestTransport_Shutdown_Deadline(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.ShutdownTransportConnsFn = func(ctx context.Context, gotTransport catena.Transport) {
		if gotTransport != transport {
			t.Errorf("expected transport %v, got %v", transport, gotTransport)
		}
	}

	// Use a dedicated server with a handler that blocks to ensure Shutdown has
	// active in-flight work and must wait until the context deadline.
	// The handler waits on request context cancellation so test cleanup relies on
	// server shutdown/close behavior, not a manual release channel.
	handlerStarted := make(chan struct{})
	transport.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(handlerStarted)
		<-r.Context().Done()
		w.WriteHeader(http.StatusOK)
	})}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer listener.Close()

	// start server in background
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = transport.server.Serve(listener)
	}()

	// Ensure one request is in-flight before shutdown.
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		_, _ = http.Get("http://" + listener.Addr().String())
	}()

	select {
	case <-handlerStarted:
	case <-time.After(time.Second):
		t.Fatal("handler did not start in time")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err = transport.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected DeadlineExceeded error, got %v", err)
	}

	// request should be released by shutdown/force-close behavior
	// via request context cancellation.
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Error("expected request to be released after context deadline, but it was not")
	}

	// make sure server stops and goroutine exits
	select {
	case <-serveDone:
	case <-time.After(time.Second):
		t.Error("expected server to shut down after context deadline, but it did not")
	}
}

func TestWriteHTTPResult_DefaultType(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{Code: catena.StatusCodeOk}
	transport, _ := makeTestTransport(t)
	transport.writeHTTPResult(rec, result, nil)
	assertStatus(t, rec, http.StatusOK)
}

func TestTransport_ReadAsset_CompressionQueryParam_Gzip(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	dp := st2138.DataPayload{
		Metadata: map[string]string{"content-type": "text/plain"},
		Payload:  []byte("test asset data for compression"),
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		if req.Fqoid != "test.txt" {
			t.Errorf("expected fqoid 'test.txt', got %s", req.Fqoid)
		}
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/test.txt?compression=GZIP", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)
	assertStatus(t, rec, http.StatusOK)

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	payload, ok := result["payload"].(map[string]any)
	if !ok {
		t.Fatal("expected payload field in response")
	}
	if payload["payload_encoding"] != "GZIP" {
		t.Errorf("expected payload_encoding GZIP, got %v", payload["payload_encoding"])
	}
}

func TestTransport_ReadAsset_CompressionQueryParam_Deflate(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	dp := st2138.DataPayload{
		Metadata: map[string]string{"content-type": "text/plain"},
		Payload:  []byte("test asset data for compression"),
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		if req.Fqoid != "test.txt" {
			t.Errorf("expected fqoid 'test.txt', got %s", req.Fqoid)
		}
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/test.txt?compression=DEFLATE", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)
	assertStatus(t, rec, http.StatusOK)

	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	payload, ok := result["payload"].(map[string]any)
	if !ok {
		t.Fatal("expected payload field in response")
	}
	if payload["payload_encoding"] != "DEFLATE" {
		t.Errorf("expected payload_encoding DEFLATE, got %v", payload["payload_encoding"])
	}
}

func TestTransport_ReadAsset_CompressionQueryParam_Uncompressed(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	original := []byte("test asset data")
	gzData, _ := st2138.CompressGzip(original)
	dp := st2138.DataPayload{
		Metadata:        map[string]string{"content-type": "text/plain"},
		Payload:         gzData,
		PayloadEncoding: st2138.EncodingGzip,
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		if req.Fqoid != "test.txt" {
			t.Errorf("expected fqoid 'test.txt', got %s", req.Fqoid)
		}
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/test.txt?compression=UNCOMPRESSED", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)
	assertStatus(t, rec, http.StatusOK)
}

func TestTransport_Connect_StreamingNotSupported(t *testing.T) {
	transport, _ := makeTestTransport(t)
	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/connect", nil)
	rec := httptest.NewRecorder()
	w := &noFlusher{ResponseWriter: rec}

	transport.handleConnect(w, req)

	assertStatus(t, rec, http.StatusInternalServerError)
	errMsg := assertHasError(t, rec)
	if !strings.Contains(errMsg, "streaming") && !strings.Contains(errMsg, "Internal") {
		t.Errorf("expected error to mention streaming or Internal, got %s", errMsg)
	}
}

func TestWriteHTTPStatusResult_ProdMode(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{Code: catena.StatusCodeNotFound, Error: "detailed internal error"}
	transport, runtime := makeTestTransport(t)
	runtime.Dev = false
	transport.writeHTTPStatusResult(rec, result)

	assertBodyContains(t, rec, "Not Found")
	assertBodyNotContains(t, rec, "detailed internal error")
}

func TestWriteValueResult_WriteError(t *testing.T) {
	value, _ := st2138.ToValue(int32(1))
	rec := httptest.NewRecorder()
	w := &failWriter{ResponseWriter: rec, failOnWrite: true}

	NewTransport(config.RestOptions{}).writeValueResult(w, value, http.StatusOK)

	if rec.Code != http.StatusInternalServerError && rec.Code != http.StatusOK {
		t.Errorf("expected status 500 or 200 (if header already sent), got %d", rec.Code)
	}
}

func TestWriteDeviceResult_WriteError(t *testing.T) {
	device, err := st2138.NewDevice(0).Build()
	if err != nil {
		t.Fatalf("expected no error for builder with valid value, got %v", err)
	}
	rec := httptest.NewRecorder()
	w := &failWriter{ResponseWriter: rec, failOnWrite: true}

	NewTransport(config.RestOptions{}).writeDeviceResult(w, device, http.StatusOK)

	assertStatus(t, rec, http.StatusOK)
}

func TestWriteAssetResult_WriteError(t *testing.T) {
	asset, _ := st2138.ToAsset(st2138.DataPayload{Payload: []byte("x")}, false)
	rec := httptest.NewRecorder()
	w := &failWriter{ResponseWriter: rec, failOnWrite: true}

	NewTransport(config.RestOptions{}).writeAssetResult(w, asset, http.StatusOK)

	assertStatus(t, rec, http.StatusOK)
}

func TestWriteHTTPResult_WithError_NonDev(t *testing.T) {
	rec := httptest.NewRecorder()
	result := catena.StatusResult{Code: catena.StatusCodeNotFound, Error: "internal detail"}
	transport, runtime := makeTestTransport(t)
	runtime.Dev = false
	transport.writeHTTPResult(rec, result, st2138.Value{})

	assertBodyNotContains(t, rec, "internal detail")
}

func TestSendSSEEvent_MarshalError(t *testing.T) {
	origMarshal := marshalSSEFunc
	defer func() { marshalSSEFunc = origMarshal }()
	marshalSSEFunc = func(msg proto.Message) ([]byte, error) {
		return nil, fmt.Errorf("marshal failed")
	}

	transport, _ := makeTestTransport(t)
	rec := httptest.NewRecorder()
	var w http.ResponseWriter = rec
	flusher := w.(http.Flusher)
	update := &protos.PushUpdates{Slot: 0}

	err := transport.sendSSEEvent(rec, flusher, update)
	if err == nil || err.Error() != "marshal failed" {
		t.Errorf("expected 'marshal failed' error, got %v", err)
	}
}

func TestSendSSEEvent_WriteFailure(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := httptest.NewRecorder()
	w := &failFlusherWriter{ResponseRecorder: rec, failAfterN: 0}
	update := &protos.PushUpdates{
		Slot: 0,
		Kind: &protos.PushUpdates_Value{
			Value: &protos.PushUpdates_PushValue{
				Oid:   "test/param",
				Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: 1}},
			},
		},
	}

	err := transport.sendSSEEvent(w, w, update)
	if err == nil {
		t.Error("expected error when writer fails")
	}
}

func TestTransport_Connect_PushUpdates(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	rec, cancel := setupSSEConnection(t, transport)

	connection.Updates <- &protos.PushUpdates{
		Slot: 0,
		Kind: &protos.PushUpdates_Value{
			Value: &protos.PushUpdates_PushValue{
				Oid:   "brightness",
				Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: 42}},
			},
		},
	}

	time.Sleep(100 * time.Millisecond)
	cleanupSSE(cancel)

	sseBody := rec.Body.String()
	if !strings.Contains(sseBody, "brightness") {
		t.Errorf("expected SSE body to contain 'brightness' from SetValue notification, got %s", sseBody)
	}
}

func TestTransport_Connect_ServerShutdown(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	_, cancel := setupSSEConnection(t, transport)

	connection.Done <- struct{}{}
	cancel()

	if runtime.RegisterCalls != runtime.DeregisterCalls {
		t.Errorf("expected deregister calls to match register calls after server shutdown, got %d deregister calls and %d register calls", runtime.DeregisterCalls, runtime.RegisterCalls)
	}
}

func TestTransport_Connect_TokenExpired(t *testing.T) {
	transport := NewTransport(config.RestOptions{Port: 8080})

	built, err := catena.NewServer(catena.ServerOptions{
		AuthzEnabled: true,
		IsDev:        true,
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

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		exp := time.Now().Add(3 * time.Second)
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

		rec := &sseStartedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{})}
		req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/connect", nil)
		req.Header.Set("Authorization", signed)
		done := make(chan struct{})
		go func() {
			transport.handleConnect(rec, req)
			close(done)
		}()

		select {
		case <-rec.started:
		case <-done:
			// Rejected before the stream opened, so the token expired before
			// registration. Try again with a fresh token.
			if attempt == maxAttempts {
				t.Fatalf("handler rejected token before SSE stream opened: status=%d body=%q", rec.Code, rec.Body.String())
			}
			continue
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the SSE stream to open")
		}

		// The stream is open. Wait for the connection to close on expiry.
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("SSE handler did not return after token expiry")
		}

		assertStatus(t, rec.ResponseRecorder, http.StatusOK)
		body := rec.Body.String()
		if !strings.Contains(body, "event: error\n") {
			t.Fatalf("expected an SSE error event, got %q", body)
		}
		if !strings.Contains(body, `"code":401`) {
			t.Errorf("expected unauthenticated status 401, got %q", body)
		}
		if !strings.Contains(body, "JWS token expired") {
			t.Errorf("expected token-expired message, got %q", body)
		}
		return
	}
}

// sseStartedWriter closes started on the first Flush. handleConnect only
// flushes after it has accepted the token and written HTTP 200.
type sseStartedWriter struct {
	*httptest.ResponseRecorder
	started chan struct{}
	once    sync.Once
}

func (w *sseStartedWriter) Flush() {
	w.ResponseRecorder.Flush()
	w.once.Do(func() { close(w.started) })
}

func TestHandleConnect_UpdateEventWriteFailure(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	rec := httptest.NewRecorder()
	w := &failFlusherWriter{ResponseRecorder: rec, failAfterN: 1}
	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/connect", nil)

	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)

	done := make(chan struct{})
	go func() {
		transport.handleConnect(w, req)
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)

	// push an update multiple times to trigger the write failure in failFlusherWriter
	update := &protos.PushUpdates{
		Slot: 0,
		Kind: &protos.PushUpdates_Value{
			Value: &protos.PushUpdates_PushValue{
				Oid:   "test/param",
				Value: &protos.Value{Kind: &protos.Value_Int32Value{Int32Value: 42}},
			},
		},
	}
	connection.Updates <- update
	connection.Updates <- update

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not exit after update write failure")
	}

	if runtime.RegisterCalls != runtime.DeregisterCalls {
		t.Errorf("expected deregister calls to match register calls after update event failure, got %d deregister calls and %d register calls", runtime.DeregisterCalls, runtime.RegisterCalls)
	}
}

func TestRouting_BasePathOnly(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/", "")
	assertStatus(t, rec, http.StatusBadRequest)
	assertHasError(t, rec)
}

func TestTransport_ReadAsset_CompressionQueryParam_Invalid(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	dp := st2138.DataPayload{
		Metadata: map[string]string{"content-type": "text/plain"},
		Payload:  []byte("test data"),
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/test.txt?compression=INVALID", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
}

func TestTransport_ReadAsset_NoCompressionParam(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	dp := st2138.DataPayload{
		Metadata: map[string]string{"content-type": "text/plain"},
		Payload:  []byte("uncompressed data"),
	}
	asset, _ := st2138.ToAsset(dp, true)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		return []st2138.Asset{asset}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/test.txt", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestTransport_ReadAsset_CompressionWithError(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.ReadAssetFn = func(ctx catena.TransportContext, req catena.ReadAssetRequest) ([]st2138.Asset, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "asset not found")
	}

	req := httptest.NewRequest(http.MethodGet, "/st2138-api/v1/0/asset/missing?compression=GZIP", nil)
	rec := httptest.NewRecorder()
	transport.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status %d, got %d", http.StatusNotFound, rec.Code)
	}
}

// =============================================================================
// Test: ParamInfo endpoint
// =============================================================================
func TestTransport_ParamInfo(t *testing.T) {
	t.Run("unary route", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		handlerCalled := false
		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			handlerCalled = true
			// Mirroring the C++ controller, REST builds the fqoid by prepending "/"
			// to each path segment after the endpoint.
			if req.OidPrefix != "text_box" {
				t.Errorf("expected oidPrefix 'text_box', got %s", req.OidPrefix)
			}
			if req.Recursive {
				t.Error("expected recursive=false for unary call")
			}
			box := st2138.PolyglotText{"en": "Text Box"}
			return []st2138.ParamInfo{
				st2138.NewParamInfo("text_box", box, st2138.ParamTypeString, "", 0),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/text_box", "")

		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "application/json")
		if !handlerCalled {
			t.Error("registered handler was not called")
		}

		response := parseJSONBody(t, rec)
		info, ok := response["info"].(map[string]any)
		if !ok {
			t.Fatalf("expected 'info' object in response, got %v", response)
		}
		if info["oid"] != "text_box" {
			t.Errorf("expected info.oid='text_box', got %v", info["oid"])
		}
		if info["type"] != "STRING" {
			t.Errorf("expected info.type='STRING', got %v", info["type"])
		}
	})

	t.Run("Nested fqoid", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		receivedOidPrefix := ""
		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			receivedOidPrefix = req.OidPrefix
			return []st2138.ParamInfo{
				st2138.NewParamInfo(req.OidPrefix, nil, st2138.ParamTypeInt32, "", 0),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/parent/child", "")
		assertStatus(t, rec, http.StatusOK)
		if receivedOidPrefix != "parent/child" {
			t.Errorf("expected oidPrefix 'parent/child', got %s", receivedOidPrefix)
		}
	})

	t.Run("NotFound", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "Parameter not found: missing")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/missing", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "Parameter not found") {
			t.Errorf("expected 'Parameter not found' message, got %q", err)
		}
	})

	// TestTransport_ParamInfo_UnaryEmptyOk verifies that a unary handler which
	// reports success but produces no parameter is treated as an internal contract
	// violation, not a fabricated NotFound.
	t.Run("UnaryEmptyOk", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/missing", "")
		assertStatus(t, rec, http.StatusInternalServerError)
	})

	t.Run("HandlerError", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "param not found")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/text_box", "")
		assertStatus(t, rec, http.StatusNotFound)
	})

	t.Run("MethodNotAllowed", func(t *testing.T) {
		transport, _ := makeTestTransport(t)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/param-info/text_box", "")
		assertStatus(t, rec, http.StatusMethodNotAllowed)
	})

	// TestTransport_ParamInfo_UnaryRecursiveRejected verifies the C++ rule that
	// recursive cannot be combined with a unary response.
	t.Run("UnaryRecursiveRejected", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		handlerCalled := false
		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			handlerCalled = true
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/text_box?recursive=true", "")
		assertStatus(t, rec, http.StatusBadRequest)
		if err := assertHasError(t, rec); !strings.Contains(err, "Recursive") {
			t.Errorf("expected 'Recursive ...' error message, got %q", err)
		}
		if handlerCalled {
			t.Error("handler should not be called when validation fails")
		}
	})

	// TestTransport_ParamInfo_UnaryMissingFqoidRejected verifies the C++ rule that
	// a unary request must include an fqoid.
	t.Run("UnaryMissingFqoidRejected", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)
		handlerCalled := false
		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			handlerCalled = true
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info", "")
		assertStatus(t, rec, http.StatusBadRequest)
		if err := assertHasError(t, rec); !strings.Contains(err, "Unary request must include fqoid") {
			t.Errorf("expected 'Unary request must include fqoid' error, got %q", err)
		}
		if handlerCalled {
			t.Error("handler should not be called when validation fails")
		}
	})

	// TestTransport_ParamInfo_RecursivePresenceOnly verifies the C++ semantics where
	// the presence of the `recursive` query parameter enables recursion regardless
	// of its value (so ?recursive=false STILL enables recursion).
	t.Run("RecursivePresenceOnly", func(t *testing.T) {
		cases := []struct {
			name  string
			query string
			want  bool
		}{
			{name: "no flag", query: "", want: false},
			{name: "recursive=true", query: "?recursive=true", want: true},
			{name: "recursive=false still enables", query: "?recursive=false", want: true},
			{name: "recursive with no value", query: "?recursive", want: true},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				transport, runtime := makeTestTransport(t)
				var gotRecursive bool
				runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
					gotRecursive = req.Recursive
					return []st2138.ParamInfo{
						st2138.NewParamInfo("a", nil, st2138.ParamTypeInt32, "", 0),
					}, catena.StatusWithCode(catena.StatusCodeOk, "")
				}

				rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/stream"+tc.query, "")
				assertStatus(t, rec, http.StatusOK)
				if gotRecursive != tc.want {
					t.Errorf("recursive: got %v, want %v", gotRecursive, tc.want)
				}
			})
		}
	})
	t.Run("StreamRoute", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			if req.OidPrefix != "parent" {
				t.Errorf("expected oidPrefix 'parent', got %s", req.OidPrefix)
			}
			if !req.Recursive {
				t.Error("expected recursive=true")
			}
			return []st2138.ParamInfo{
				st2138.NewParamInfo("parent", nil, st2138.ParamTypeStruct, "", 0),
				st2138.NewParamInfo("parent/child1", nil, st2138.ParamTypeInt32, "", 0),
				st2138.NewParamInfo("parent/child2", nil, st2138.ParamTypeStringArray, "", 3),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/parent/stream?recursive=true", "")

		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		body := rec.Body.String()
		dataCount := strings.Count(body, "data:")
		if dataCount != 3 {
			t.Errorf("expected 3 SSE data events, got %d\nbody:\n%s", dataCount, body)
		}
		if !strings.Contains(body, `"oid":"parent/child2"`) {
			t.Errorf("expected child2 entry in stream, got body:\n%s", body)
		}
	})

	t.Run("TopLevelStreamRoute", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			if req.OidPrefix != "" {
				t.Errorf("expected empty oidPrefix for top-level stream, got %q", req.OidPrefix)
			}
			return []st2138.ParamInfo{
				st2138.NewParamInfo("a", nil, st2138.ParamTypeInt32, "", 0),
				st2138.NewParamInfo("b", nil, st2138.ParamTypeFloat32, "", 0),
			}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/stream", "")
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		body := rec.Body.String()
		if strings.Count(body, "data:") != 2 {
			t.Errorf("expected 2 SSE data events for top-level stream, got body:\n%s", body)
		}
	})

	// TestTransport_ParamInfo_TopLevelStream_EmptyOk verifies that an empty
	// top-level result is a well-formed empty event stream (200), not a fabricated
	// NotFound. Handlers own NotFound for genuinely missing oids.
	t.Run("TopLevelStream_EmptyOk", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/stream", "")
		assertStatus(t, rec, http.StatusOK)
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Errorf("expected Content-Type 'text/event-stream', got %q", ct)
		}
		if body := rec.Body.String(); strings.Contains(body, "data:") {
			t.Errorf("expected no data events, got %q", body)
		}
	})

	// If BL just returns an error right away that can be returned as a http code
	t.Run("StreamErrorNoneSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "param not found")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/missing/stream", "")
		assertStatus(t, rec, http.StatusNotFound)
		if err := assertHasError(t, rec); !strings.Contains(err, "param not found") {
			t.Errorf("expected 'param not found' message, got %q", err)
		}
	})

	// hit the branch where BL streams some params, locking in the 200, then the handler returns an error.
	// The transport can no longer change the HTTP status, so it reports the failure in-band as an SSE
	// "error" event carrying the status code (and, in dev mode, the detailed message).
	t.Run("StreamErrorAfterSomeSent", func(t *testing.T) {
		transport, runtime := makeTestTransport(t)

		runtime.ParamInfoFn = func(ctx catena.TransportContext, req catena.ParamInfoRequest) ([]st2138.ParamInfo, catena.StatusResult) {
			return []st2138.ParamInfo{
				st2138.NewParamInfo("parent/child1", nil, st2138.ParamTypeInt32, "", 0),
			}, catena.StatusWithCode(catena.StatusCodeInternal, "boom")
		}

		rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/param-info/parent/stream?recursive=true", "")

		// The first chunk committed the SSE 200, so the late error is reported as
		// an SSE "error" event rather than by rewriting the HTTP status.
		assertStatus(t, rec, http.StatusOK)
		assertContentType(t, rec, "text/event-stream")

		body := rec.Body.String()
		if dataCount := strings.Count(body, "data:"); dataCount != 2 {
			t.Errorf("expected the sent chunk plus the error event, got %d data events\nbody:\n%s", dataCount, body)
		}
		if !strings.Contains(body, `"oid":"parent/child1"`) {
			t.Errorf("expected the sent chunk in the stream, got body:\n%s", body)
		}
		if !strings.Contains(body, "event: error\n") {
			t.Errorf("expected an SSE error event, got body:\n%s", body)
		}
		if !strings.Contains(body, `"code":500`) {
			t.Errorf("expected the error event to carry status code 500, got body:\n%s", body)
		}
		if !strings.Contains(body, "boom") {
			t.Errorf("expected the dev-mode error message in the error event, got body:\n%s", body)
		}
	})
}

// =============================================================================
// Test: Languages endpoint
// =============================================================================

func TestTransport_Languages_Route(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	handlerCalled := false
	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		handlerCalled = true
		if req.Slot != 0 {
			t.Errorf("expected slot 0, got %d", req.Slot)
		}
		return []string{"en", "fr", "es", "de"}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/languages", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")
	if !handlerCalled {
		t.Error("registered handler was not called")
	}

	var response []string
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	expected := []string{"en", "fr", "es", "de"}
	if len(response) != len(expected) {
		t.Fatalf("expected %d languages, got %d", len(expected), len(response))
	}
	for i, lang := range expected {
		if response[i] != lang {
			t.Errorf("language[%d]: expected %q, got %q", i, lang, response[i])
		}
	}
}

func TestTransport_Languages_EmptyList(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/languages", "")
	assertStatus(t, rec, http.StatusOK)
	assertContentType(t, rec, "application/json")

	var response []string
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if len(response) != 0 {
		t.Errorf("expected empty languages list, got %v", response)
	}
	if !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
		t.Errorf("expected bare JSON array, got %q", rec.Body.String())
	}
}

func TestTransport_Languages_HandlerError(t *testing.T) {
	transport, runtime := makeTestTransport(t)

	runtime.ListLanguagesFn = func(ctx catena.TransportContext, req catena.ListLanguagesRequest) ([]string, catena.StatusResult) {
		return nil, catena.StatusWithCode(catena.StatusCodeNotFound, "no languages handler registered")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/languages", "")
	assertStatus(t, rec, http.StatusNotFound)
}

func TestTransport_Languages_MethodNotAllowed(t *testing.T) {
	transport, _ := makeTestTransport(t)
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/languages", "")
	assertStatus(t, rec, http.StatusMethodNotAllowed)
}
func TestTransport_LanguagePackGetSuccess(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		if req.Slot != 0 {
			t.Fatalf("expected slot 0, got %d", req.Slot)
		}
		if req.Language != "es" {
			t.Fatalf("expected language es, got %s", req.Language)
		}

		return catena.NewLanguagePack().
			WithName("Spanish").
			WithWords(map[string]string{
				"greeting": "Hola",
				"parting":  "Adiós",
			}), catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/language-pack/es", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Spanish") {
		t.Fatalf("expected response body to contain Spanish, got %s", rec.Body.String())
	}
}

func TestTransport_LanguagePackGetError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeNotFound, "language pack not found")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/language-pack/de", "")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackGetNilProto(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	// Handler reports success but returns an empty (nil-proto) pack. This is a
	// handler contract violation and must surface as 500, not overwrite the OK
	// result with a 404.
	runtime.LanguagePackFn = func(ctx catena.TransportContext, req catena.ReadLanguagePackRequest) (catena.LanguagePack, catena.StatusResult) {
		return catena.LanguagePack{}, catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/language-pack/es", "")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status 500, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackPostSuccess(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
		if req.Slot != 0 {
			t.Fatalf("expected slot 0, got %d", req.Slot)
		}
		if req.Language != "fr" {
			t.Fatalf("expected language fr, got %s", req.Language)
		}

		if req.LanguagePack.Proto == nil || req.LanguagePack.GetName() != "French" {
			t.Fatalf("expected French language pack, got %#v", req.LanguagePack.Proto)
		}

		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	body := `{"name":"French","words":{"greeting":"Bonjour","parting":"Au revoir"}}`
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/language-pack/fr", body)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackPostError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodePermissionDenied, "not allowed")
	}

	body := `{"name":"French"}`
	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/language-pack/fr", body)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected status 403, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackPutSuccess(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.UpdateLanguageFn = func(ctx catena.TransportContext, req catena.UpdateLanguagePackRequest) catena.StatusResult {
		if req.Language != "fr" {
			t.Fatalf("expected language fr, got %s", req.Language)
		}

		if req.LanguagePack.Proto == nil || req.LanguagePack.GetName() != "French Updated" {
			t.Fatalf("expected updated French language pack, got %#v", req.LanguagePack.Proto)
		}

		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	body := `{"name":"French Updated","words":{"greeting":"Salut"}}`
	rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/language-pack/fr", body)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackDeleteSuccess(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.DeleteLanguageFn = func(ctx catena.TransportContext, req catena.DeleteLanguagePackRequest) catena.StatusResult {
		if req.Language != "fr" {
			t.Fatalf("expected language fr, got %s", req.Language)
		}

		return catena.StatusWithCode(catena.StatusCodeOk, "")
	}

	rec := makeRequest(t, transport, http.MethodDelete, "/st2138-api/v1/0/language-pack/fr", "")

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackDeleteError(t *testing.T) {
	transport, runtime := makeTestTransport(t)
	runtime.DeleteLanguageFn = func(ctx catena.TransportContext, req catena.DeleteLanguagePackRequest) catena.StatusResult {
		return catena.StatusWithCode(catena.StatusCodeNotFound, "language pack not found")
	}

	rec := makeRequest(t, transport, http.MethodDelete, "/st2138-api/v1/0/language-pack/fr", "")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackInvalidJSON(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/language-pack/fr", `{invalid json}`)

	assertStatus(t, rec, http.StatusBadRequest)
	const expectedErrorMessage = "invalid language pack request body"
	if errorMsg := assertHasError(t, rec); errorMsg != expectedErrorMessage {
		t.Errorf("expected error %q, got %q", expectedErrorMessage, errorMsg)
	}
}

func TestTransport_LanguagePackMissingLanguage(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodGet, "/st2138-api/v1/0/language-pack", "")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_LanguagePackUnsupportedMethod(t *testing.T) {
	transport, _ := makeTestTransport(t)

	rec := makeRequest(t, transport, http.MethodPatch, "/st2138-api/v1/0/language-pack/fr", "")

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status 405, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTransport_NewTransport_MaxBodyBytes(t *testing.T) {

	const commandBody = `{"string_value":"x"}`

	newTransportWithCommandHandler := func(t *testing.T, maxBodyBytes int, dev bool) (*Transport, *bool) {
		t.Helper()

		transport := NewTransport(config.RestOptions{Port: 8080, MaxBodyBytes: maxBodyBytes, MaxAssetBodyBytes: -1})
		runtime := transporttest.MakeStubServerRuntime(t)
		runtime.Dev = dev
		transport.runtime = runtime

		handlerCalled := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		return transport, &handlerCalled
	}

	t.Run("accepts a body exactly at the limit", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, len(commandBody), true)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusOK)
		if !*handlerCalled {
			t.Error("handler should be called when the body is exactly at the limit")
		}
	})

	t.Run("rejects a body over the size limit", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, len(commandBody)-1, true)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if *handlerCalled {
			t.Error("handler should not be called when the body is one byte over the limit")
		}
	})

	t.Run("allows an empty body when the limit is zero", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, 0, true)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", "")

		assertStatus(t, rec, http.StatusOK)
		if !*handlerCalled {
			t.Error("handler should be called for an empty body when the limit is zero")
		}
	})

	t.Run("rejects a non-empty body when the limit is zero", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, 0, true)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if *handlerCalled {
			t.Error("handler should not be called when the limit is zero and the body is non-empty")
		}
	})

	t.Run("accepts a large body when the limit is negative", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, -1, true)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusOK)
		if !*handlerCalled {
			t.Error("handler should be called when the limit is negative")
		}
	})

	t.Run("standard phrase outside of dev mode", func(t *testing.T) {
		transport, handlerCalled := newTransportWithCommandHandler(t, len(commandBody)-1, false)

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, http.StatusText(http.StatusRequestEntityTooLarge))
		assertBodyNotContains(t, rec, "request body too large")
		if *handlerCalled {
			t.Error("handler should not be called when the body exceeds the limit")
		}
	})
}

func TestTransport_NewTransport_MaxAssetBodyBytes(t *testing.T) {
	const commandBody = `{"string_value":"x"}`

	newTransport := func(t *testing.T, maxBodyBytes, maxAssetBodyBytes int) (*Transport, *transporttest.StubServerRuntime) {
		t.Helper()

		transport := NewTransport(config.RestOptions{
			Port:              8080,
			MaxBodyBytes:      maxBodyBytes,
			MaxAssetBodyBytes: maxAssetBodyBytes,
		})
		runtime := transporttest.MakeStubServerRuntime(t)
		runtime.Dev = true
		transport.runtime = runtime
		return transport, runtime
	}

	t.Run("accepts an asset body above the general limit", func(t *testing.T) {
		transport, runtime := newTransport(t, 0, len(assetRequestBody))
		handlerCalled := false
		runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", assetRequestBody)

		assertStatus(t, rec, http.StatusNoContent)
		if !handlerCalled {
			t.Error("handler should be called when the asset body is within MaxAssetBodyBytes")
		}
	})

	t.Run("rejects an asset body over the asset limit", func(t *testing.T) {
		transport, runtime := newTransport(t, len(assetRequestBody), len(assetRequestBody)-1)
		handlerCalled := false
		runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", assetRequestBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called when the body exceeds MaxAssetBodyBytes")
		}
	})

	t.Run("keeps the general limit on other routes", func(t *testing.T) {
		transport, runtime := newTransport(t, len(commandBody)-1, len(assetRequestBody))
		handlerCalled := false
		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process", commandBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("command handler should not be called when the body exceeds MaxBodyBytes")
		}
	})

	t.Run("rejects a non-empty body when the asset limit is zero", func(t *testing.T) {
		transport, runtime := newTransport(t, len(assetRequestBody), 0)
		handlerCalled := false
		runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", assetRequestBody)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called when MaxAssetBodyBytes is zero and the body is non-empty")
		}
	})

	t.Run("accepts a body when the asset limit is negative", func(t *testing.T) {
		transport, runtime := newTransport(t, 0, -1)
		handlerCalled := false
		runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}

		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", assetRequestBody)

		assertStatus(t, rec, http.StatusNoContent)
		if !handlerCalled {
			t.Error("handler should be called when MaxAssetBodyBytes is negative")
		}
	})
}

func TestTransport_RequestBodyTooLargeRoutes(t *testing.T) {
	const body = `{"int32_value":42,"name":"padding so the body is over the limit"}`

	newTransport := func(t *testing.T) (*Transport, *transporttest.StubServerRuntime) {
		t.Helper()

		transport := NewTransport(config.RestOptions{Port: 8080, MaxBodyBytes: 8, MaxAssetBodyBytes: 8})
		runtime := transporttest.MakeStubServerRuntime(t)
		runtime.Dev = true
		transport.runtime = runtime

		return transport, runtime
	}

	t.Run("SetValue endpoint", func(t *testing.T) {
		transport, runtime := newTransport(t)
		handlerCalled := false

		runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/value/brightness", body)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called")
		}
	})

	t.Run("SetValues endpoint", func(t *testing.T) {
		transport, runtime := newTransport(t)
		handlerCalled := false

		runtime.SetValueFn = func(ctx catena.TransportContext, req catena.SetValueRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := makeRequest(t, transport, http.MethodPut, "/st2138-api/v1/0/values", body)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called")
		}
	})

	t.Run("Asset write endpoints", func(t *testing.T) {
		transport, runtime := newTransport(t)
		handlerCalled := false

		runtime.CreateAssetFn = func(ctx catena.TransportContext, req catena.CreateAssetRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/asset/logo", body)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called")
		}
	})

	t.Run("LanguagePackPost write endpoints", func(t *testing.T) {
		transport, runtime := newTransport(t)
		handlerCalled := false

		runtime.AddLanguageFn = func(ctx catena.TransportContext, req catena.CreateLanguagePackRequest) catena.StatusResult {
			handlerCalled = true
			return catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/language-pack/fr", body)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called")
		}
	})

	t.Run("CommandStream", func(t *testing.T) {
		transport, runtime := newTransport(t)
		handlerCalled := false

		runtime.CommandFn = func(ctx catena.TransportContext, req catena.ExecuteCommandRequest) ([]st2138.CommandResponse, catena.StatusResult) {
			handlerCalled = true
			return []st2138.CommandResponse{st2138.CommandNoResponse()}, catena.StatusWithCode(catena.StatusCodeOk, "")
		}
		rec := makeRequest(t, transport, http.MethodPost, "/st2138-api/v1/0/command/process/stream", body)

		assertStatus(t, rec, http.StatusRequestEntityTooLarge)
		assertBodyContains(t, rec, "request body too large")
		if handlerCalled {
			t.Error("handler should not be called")
		}
	})
}

func TestTransport_Connect_SurvivesWriteTimeout(t *testing.T) {
	runtime := transporttest.MakeStubServerRuntime(t)
	connection := transporttest.MakeTestConnection(1)
	runtime.WithConnection(connection)
	runtime.ShutdownTransportConnsFn = func(ctx context.Context, got catena.Transport) {
		select {
		case connection.Done <- struct{}{}:
		default:
		}
	}

	// Creates and starts the transport
	transport := NewTransport(config.RestOptions{
		Port:              0,
		ReadTimeout:       50 * time.Millisecond,
		ReadHeaderTimeout: 50 * time.Millisecond,
		WriteTimeout:      0,
		IdleTimeout:       50 * time.Millisecond,
		MaxBodyBytes:      0,
	})
	if err := transport.Start(context.Background(), runtime); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := transport.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})

	// Make and send the HTTP request
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transportURL := fmt.Sprintf("http://127.0.0.1:%d%s", transport.listener.Addr().(*net.TCPAddr).Port, "/st2138-api/v1/connect")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, transportURL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET connect: %v", err)
	}
	defer resp.Body.Close()

	// Read and verify the response header
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("expected Content-Type text/event-stream, got %q", got)
	}

	// Read the response body in a goroutine
	frame := make(chan string, 1)
	readErr := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				readErr <- err
				return
			}
			if strings.HasPrefix(line, "data: ") {
				frame <- line
				return
			}
		}
	}()

	// Push an update to the connection
	time.Sleep(200 * time.Millisecond)
	connection.Updates <- &protos.PushUpdates{
		Kind: &protos.PushUpdates_SlotsAdded{
			SlotsAdded: &protos.SlotList{Slots: []uint32{0, 1}},
		},
	}

	// Wait for the update to be received and verify it contains the expected data
	// and the connection is not closed due to a timeout.
	select {
	// An event was received
	case frameData := <-frame:
		if !strings.Contains(frameData, "slots_added") {
			t.Errorf("expected slots_added in the SSE frame, got %q", frameData)
		}
	// The connection was closed
	case err := <-readErr:
		t.Fatalf("SSE connection closed before the event: %v", err)

	// The timeout was reached
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the SSE frame")
	}
}

// A request carrying Request-Start reaches the handler with the parsed start
// time and a server-stamped received time.
func TestTransport_RequestStartReachesHandler(t *testing.T) {
	transport := NewTransport(config.RestOptions{Port: 0, WriteTimeout: 1 * time.Second, MaxBodyBytes: -1, MaxAssetBodyBytes: -1})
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

	rec := makeRequestWithHeaders(t, transport, http.MethodGet, "/st2138-api/v1/0/value/brightness", "",
		map[string]string{"Request-Start": fmt.Sprint(startMillis)})
	assertStatus(t, rec, http.StatusOK)

	if !gotPresent || !gotStart.Equal(time.UnixMilli(startMillis)) {
		t.Errorf("expected parsed start %v, got %v (present=%v)", time.UnixMilli(startMillis), gotStart, gotPresent)
	}
	if gotReceived.IsZero() {
		t.Error("expected non-zero received time")
	}
}

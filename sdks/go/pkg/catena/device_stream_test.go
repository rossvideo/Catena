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
 * @brief Tests for the ordered GetDevice stream.
 * @file device_stream_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package catena

import (
	"errors"
	"testing"

	"github.com/rossvideo/catena/sdks/go/pkg/protos"
	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

func TestDeviceStream(t *testing.T) {
	device := st2138.Device{Proto: &protos.Device{Slot: 1}}
	param := st2138.ParamComponent{Oid: "a", Param: st2138.Param{Proto: &protos.Param{}}}

	t.Run("sends the device then components in order", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); err != nil {
			t.Fatalf("SendDevice returned error: %v", err)
		}
		if err := stream.Send(param); err != nil {
			t.Fatalf("Send returned error: %v", err)
		}
		if len(inner.Items) != 2 {
			t.Fatalf("inner received %d chunks, want 2", len(inner.Items))
		}
		if got := inner.Items[0].Proto.GetDevice(); got != device.Proto {
			t.Errorf("first chunk device = %v, want the sent device", got)
		}
		if got := inner.Items[1].Proto.GetParam(); got.GetOid() != "a" || got.GetParam() != param.Param.Proto {
			t.Errorf("second chunk param = %v, want oid \"a\" with the sent param", got)
		}
	})

	t.Run("Send before SendDevice fails and sends nothing", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.Send(param); !errors.Is(err, ErrDeviceNotSent) {
			t.Fatalf("Send error = %v, want ErrDeviceNotSent", err)
		}
		if len(inner.Items) != 0 {
			t.Fatalf("inner received %d chunks, want 0", len(inner.Items))
		}
	})

	t.Run("second SendDevice fails and sends nothing", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); err != nil {
			t.Fatalf("first SendDevice returned error: %v", err)
		}
		if err := stream.SendDevice(device); !errors.Is(err, ErrDeviceAlreadySent) {
			t.Fatalf("second SendDevice error = %v, want ErrDeviceAlreadySent", err)
		}
		if len(inner.Items) != 1 {
			t.Fatalf("inner received %d chunks, want 1", len(inner.Items))
		}
	})

	t.Run("nil component fails and sends nothing", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); err != nil {
			t.Fatalf("SendDevice returned error: %v", err)
		}
		if err := stream.Send(nil); !errors.Is(err, ErrNilComponent) {
			t.Fatalf("Send(nil) error = %v, want ErrNilComponent", err)
		}
		if len(inner.Items) != 1 {
			t.Fatalf("inner received %d chunks, want 1", len(inner.Items))
		}
		// A nil internal proto is an identical error to nil component.
		if err := stream.Send(st2138.ParamComponent{Param: st2138.Param{Proto: nil}}); !errors.Is(err, ErrNilComponent) {
			t.Fatalf("Send(nil param) error = %v, want ErrNilComponent", err)
		}
		if len(inner.Items) != 1 {
			t.Fatalf("inner received %d chunks, want 1", len(inner.Items))
		}
	})

	t.Run("typed-nil component pointer fails and sends nothing", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); err != nil {
			t.Fatalf("SendDevice returned error: %v", err)
		}
		if err := stream.Send((*st2138.ParamComponent)(nil)); !errors.Is(err, ErrNilComponent) {
			t.Fatalf("Send(nil) error = %v, want ErrNilComponent", err)
		}
		if len(inner.Items) != 1 {
			t.Fatalf("inner received %d chunks, want 1", len(inner.Items))
		}
	})

	t.Run("nil device fails and sends nothing", func(t *testing.T) {
		inner := &sliceStream[st2138.DeviceComponent]{}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(st2138.Device{}); !errors.Is(err, ErrNilDeviceProto) {
			t.Fatalf("SendDevice error = %v, want ErrNilDeviceProto", err)
		}
		if len(inner.Items) != 0 {
			t.Fatalf("inner received %d chunks, want 0", len(inner.Items))
		}
	})

	t.Run("propagates inner Send errors", func(t *testing.T) {
		wantErr := errors.New("inner failed")
		inner := &sliceStream[st2138.DeviceComponent]{Err: wantErr, FailAfter: 1}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); err != nil {
			t.Fatalf("SendDevice returned error: %v", err)
		}
		if err := stream.Send(param); !errors.Is(err, wantErr) {
			t.Fatalf("Send error = %v, want %v", err, wantErr)
		}
	})

	t.Run("Inner errors don't set deviceSent", func(t *testing.T) {
		wantErr := errors.New("inner failed")
		inner := &sliceStream[st2138.DeviceComponent]{Err: wantErr, FailAfter: 0}
		stream := &deviceStream{inner: inner}

		if err := stream.SendDevice(device); !errors.Is(err, wantErr) {
			t.Fatalf("SendDevice error = %v, want %v", err, wantErr)
		}
		if stream.deviceSent {
			t.Fatalf("deviceSent = true, want false")
		}
	})
}

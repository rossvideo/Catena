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
 * @brief Ordered device stream for GetDevice handlers.
 * @file device_stream.go
 * @author Keon Foster (keon.foster@rossvideo.com)
 * @date 2026-12-04
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package catena

import (
	"errors"

	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

// Errors returned by DeviceStream when a handler sends out of order.
var (
	ErrDeviceNotSent     = errors.New("device stream: SendDevice must be called before Send")
	ErrDeviceAlreadySent = errors.New("device stream: SendDevice called more than once")
	ErrNilComponent      = errors.New("device stream: nil component")
	ErrNilDeviceProto    = errors.New("device stream: nil device proto")
)

// DeviceStream is the handler-facing sink for a GetDevice response. The device
// (or a skeleton of it) goes first, exactly once, through SendDevice; the
// components that fill in the rest follow through Send. Anything a
// GetComponentHandler returns can be streamed as-is.
//
// Out-of-order calls fail without sending: Send before SendDevice returns
// ErrDeviceNotSent, and a second SendDevice returns ErrDeviceAlreadySent.
type DeviceStream interface {
	SendDevice(d st2138.Device) error
	Send(c st2138.Component) error
}

// deviceStream is the server's DeviceStream: it enforces the send order and
// converts each call to a DeviceComponent chunk on the wrapped stream.
type deviceStream struct {
	inner      Stream[st2138.DeviceComponent]
	deviceSent bool
}

var _ DeviceStream = (*deviceStream)(nil)

// SendDevice sends d as the stream's Device chunk.
func (s *deviceStream) SendDevice(d st2138.Device) error {
	if s.deviceSent {
		return ErrDeviceAlreadySent
	}
	if d.Proto == nil {
		return ErrNilDeviceProto
	}
	if err := s.inner.Send(st2138.DeviceComponentOfDevice(d)); err != nil {
		return err
	}
	s.deviceSent = true
	return nil
}

// Send sends c as one component chunk.
func (s *deviceStream) Send(c st2138.Component) error {
	if !s.deviceSent {
		return ErrDeviceNotSent
	}
	dc := st2138.DeviceComponentOf(c)
	if dc.Proto == nil {
		return ErrNilComponent
	}
	return s.inner.Send(dc)
}

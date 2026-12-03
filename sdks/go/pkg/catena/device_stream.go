
package catena

import (
	"errors"

	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

var (
	ErrDeviceNotSent     = errors.New("device stream: SendDevice must be called before Send")
	ErrDeviceAlreadySent = errors.New("device stream: SendDevice called more than once")
	ErrNilComponent      = errors.New("device stream: nil component")
)

type DeviceStream interface {
	SendDevice(d st2138.Device) error
	Send(c st2138.Component) error
}

type deviceStream struct {
	inner      Stream[st2138.DeviceComponent]
	deviceSent bool
}

var _ DeviceStream = (*deviceStream)(nil)

func (s *deviceStream) SendDevice(d st2138.Device) error {
	if s.deviceSent {
		return ErrDeviceAlreadySent
	}
	s.deviceSent = true
	return s.inner.Send(st2138.DeviceComponentOfDevice(d))
}

func (s *deviceStream) Send(c st2138.Component) error {
	if !s.deviceSent {
		return ErrDeviceNotSent
	}
	if c == nil {
		return ErrNilComponent
	}
	return s.inner.Send(st2138.DeviceComponentOf(c))
}

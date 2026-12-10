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
 * @brief Tests for Component types and their DeviceComponent / ComponentResponse conversions.
 * @file device_component_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package st2138

import (
	"testing"

	"github.com/rossvideo/catena/sdks/go/pkg/protos"
)

func TestDeviceComponentOfDevice(t *testing.T) {
	device, err := NewDevice(3).Build()
	if err != nil {
		t.Fatalf("NewDevice(3).Build() failed: %v", err)
	}
	chunk := DeviceComponentOfDevice(device)

	got := chunk.Proto.GetDevice()
	if got != device.Proto {
		t.Errorf("expected the chunk to reference the device's proto, got %v", got)
	}
	if got.GetSlot() != 3 {
		t.Errorf("expected slot 3, got %d", got.GetSlot())
	}
}

func TestDeviceComponentOfDevice_NilProto(t *testing.T) {
	chunk := DeviceComponentOfDevice(Device{})
	if chunk.Proto != nil {
		t.Errorf("expected nil proto, got %v", chunk.Proto)
	}
}

// componentCase describes one Component and what both of its wire forms must
// carry: the oid (or language code) and the exact payload proto pointer.
type componentCase struct {
	name      string
	component Component
	kind      ComponentKind
	oid       string
	payload   any
}

// fromDevice extracts the oid and payload from a DeviceComponent.
func fromDevice(c *protos.DeviceComponent) (ComponentKind, string, any) {
	switch c.GetKind().(type) {
	case *protos.DeviceComponent_Param:
		return ComponentKindParam, c.GetParam().GetOid(), c.GetParam().GetParam()
	case *protos.DeviceComponent_SharedConstraint:
		return ComponentKindConstraint, c.GetSharedConstraint().GetOid(), c.GetSharedConstraint().GetConstraint()
	case *protos.DeviceComponent_Menu:
		return ComponentKindMenu, c.GetMenu().GetOid(), c.GetMenu().GetMenu()
	case *protos.DeviceComponent_Command:
		return ComponentKindCommand, c.GetCommand().GetOid(), c.GetCommand().GetCommand()
	case *protos.DeviceComponent_LanguagePack:
		return ComponentKindLanguagePack, c.GetLanguagePack().GetLanguage(), c.GetLanguagePack().GetLanguagePack()
	default:
		return ComponentKindUnused, "", nil
	}
}

// fromResponse extracts the oid and payload from a ComponentResponse.
func fromResponse(c *protos.ComponentResponse) (ComponentKind, string, any) {
	switch c.GetKind().(type) {
	case *protos.ComponentResponse_Param:
		return ComponentKindParam, c.GetParam().GetOid(), c.GetParam().GetParam()
	case *protos.ComponentResponse_SharedConstraint:
		return ComponentKindConstraint, c.GetSharedConstraint().GetOid(), c.GetSharedConstraint().GetConstraint()
	case *protos.ComponentResponse_Menu:
		return ComponentKindMenu, c.GetMenu().GetOid(), c.GetMenu().GetMenu()
	case *protos.ComponentResponse_Command:
		return ComponentKindCommand, c.GetCommand().GetOid(), c.GetCommand().GetCommand()
	case *protos.ComponentResponse_LanguagePack:
		return ComponentKindLanguagePack, c.GetLanguagePack().GetLanguage(), c.GetLanguagePack().GetLanguagePack()
	default:
		return ComponentKindUnused, "", nil
	}
}

// componentCases returns a list of valid Component cases for testing.
func componentCases(t *testing.T) []componentCase {
	t.Helper()
	param, err := NewParamInt32(42).Build()
	if err != nil {
		t.Fatalf("NewParamInt32(42).Build() failed: %v", err)
	}
	constraint, err := NewConstraintInt32Range(0, 100, 1).Build()
	if err != nil {
		t.Fatalf("NewConstraintInt32Range(0, 100, 1).Build() failed: %v", err)
	}
	menu, err := NewMenu().WithParamOids("brightness").Build()
	if err != nil {
		t.Fatalf("NewMenu().WithParamOids('brightness').Build() failed: %v", err)
	}
	command, err := NewParamEmpty().Build()
	if err != nil {
		t.Fatalf("NewParamEmpty().Build() failed: %v", err)
	}
	pack := &protos.LanguagePack{Name: "English", Words: map[string]string{"greeting": "Hello"}}

	return []componentCase{
		{
			name:      "param",
			component: ParamComponent{Oid: "brightness", Param: param},
			kind:      ComponentKindParam,
			oid:       "brightness",
			payload:   param.Proto,
		},
		{
			name:      "constraint",
			component: ConstraintComponent{Oid: "range", Constraint: constraint},
			kind:      ComponentKindConstraint,
			oid:       "range",
			payload:   constraint.Proto,
		},
		{
			name:      "menu",
			component: MenuComponent{Oid: "status/main", Menu: menu},
			kind:      ComponentKindMenu,
			oid:       "status/main",
			payload:   menu.Proto,
		},
		{
			name:      "command",
			component: CommandComponent{Oid: "reset", Command: command},
			kind:      ComponentKindCommand,
			oid:       "reset",
			payload:   command.Proto,
		},
		{
			name:      "language pack",
			component: LanguagePackComponent{Language: "en", Pack: pack},
			kind:      ComponentKindLanguagePack,
			oid:       "en",
			payload:   pack,
		},
	}
}

func TestComponent_Kind(t *testing.T) {
	for _, tc := range componentCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.component.Kind(); got != tc.kind {
				t.Errorf("Kind() = %v, want %v", got, tc.kind)
			}
		})
	}
}

func TestDeviceComponentOf(t *testing.T) {
	for _, tc := range componentCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			kind, oid, payload := fromDevice(DeviceComponentOf(tc.component).Proto)
			if kind != tc.kind {
				t.Fatalf("DeviceComponentOf(%T) produced the wrong kind, got %v, want %v", tc.component, kind, tc.kind)
			}
			if oid != tc.oid {
				t.Errorf("oid = %q, want %q", oid, tc.oid)
			}
			if payload != tc.payload {
				t.Errorf("expected the chunk to reference the component's proto, got %v", payload)
			}
		})
	}
}

func TestDeviceComponentOf_NilComponent(t *testing.T) {
	chunk := DeviceComponentOf(nil)
	if chunk.Proto != nil {
		t.Errorf("expected nil proto, got %v", chunk.Proto)
	}
}

func TestComponentResponseOf(t *testing.T) {
	for _, tc := range componentCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			kind, oid, payload := fromResponse(ComponentResponseOf(tc.component).Proto)
			if kind != tc.kind {
				t.Fatalf("ComponentResponseOf(%T) produced the wrong kind, got %v, want %v", tc.component, kind, tc.kind)
			}
			if oid != tc.oid {
				t.Errorf("oid = %q, want %q", oid, tc.oid)
			}
			if payload != tc.payload {
				t.Errorf("expected the response to reference the component's proto, got %v", payload)
			}
		})
	}
}

func TestComponentResponseOf_NilComponent(t *testing.T) {
	chunk := ComponentResponseOf(nil)
	if chunk.Proto != nil {
		t.Errorf("expected nil proto, got %v", chunk.Proto)
	}
}

func TestComponent_NilProtoPayload(t *testing.T) {
	for _, c := range []Component{
		ParamComponent{Oid: "a"},
		ConstraintComponent{Oid: "a"},
		MenuComponent{Oid: "g/m"},
		CommandComponent{Oid: "a"},
		LanguagePackComponent{Language: "en"},
	} {
		if DeviceComponentOf(c).Proto != nil {
			t.Errorf("DeviceComponentOf(%T) with nil payload is not empty", c)
		}
		if ComponentResponseOf(c).Proto != nil {
			t.Errorf("ComponentResponseOf(%T) with nil payload is not empty", c)
		}
	}
}

// typed-nil pointers should be treated as nil components and return empty DeviceComponent / ComponentResponse chunks.
func TestComponent_NilComponent(t *testing.T) {
	var testCases = []struct {
		name      string
		component Component
	}{
		{"ParamComponent", (*ParamComponent)(nil)},
		{"ConstraintComponent", (*ConstraintComponent)(nil)},
		{"MenuComponent", (*MenuComponent)(nil)},
		{"CommandComponent", (*CommandComponent)(nil)},
		{"LanguagePackComponent", (*LanguagePackComponent)(nil)},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if DeviceComponentOf(tc.component).Proto != nil {
				t.Errorf("DeviceComponentOf(%T) is not empty", tc.component)
			}
			if ComponentResponseOf(tc.component).Proto != nil {
				t.Errorf("ComponentResponseOf(%T) is not empty", tc.component)
			}
		})
	}
}

func TestComponentKindConstants(t *testing.T) {
	tests := []struct {
		name     string
		kind     ComponentKind
		expected int32
	}{
		{"UNUSED", ComponentKindUnused, 0},
		{"PARAM", ComponentKindParam, 1},
		{"CONSTRAINT", ComponentKindConstraint, 2},
		{"MENU", ComponentKindMenu, 3},
		{"COMMAND", ComponentKindCommand, 4},
		{"LANGUAGE_PACK", ComponentKindLanguagePack, 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if int32(tt.kind) != tt.expected {
				t.Errorf("ComponentKind %s = %d, want %d", tt.name, tt.kind, tt.expected)
			}
		})
	}
}

// TestComponentKind_IsValid tests that the st2138 enum values validate correctly.
func TestComponentKind_IsValid(t *testing.T) {
	for _, kind := range []ComponentKind{
		ComponentKindParam,
		ComponentKindConstraint,
		ComponentKindMenu,
		ComponentKindCommand,
		ComponentKindLanguagePack,
	} {
		if !kind.IsValid() {
			t.Errorf("expected %v to be valid", kind)
		}
	}
	for _, kind := range []ComponentKind{
		ComponentKindUnused,
		ComponentKind(999),
	} {
		if kind.IsValid() {
			t.Errorf("expected %v to be invalid", kind)
		}
	}
}

// TestComponentKind_ProtoEnum tests that the proto enum values validate correctly.
func TestComponentKind_ProtoEnum(t *testing.T) {
	for kind := range protos.GetComponentPayload_ComponentKind_name {
		got := ComponentKind(kind)
		if got == ComponentKindUnused {
			if got.IsValid() {
				t.Errorf("expected %v to be invalid", got)
			}
		} else {
			if !got.IsValid() {
				t.Errorf("expected %v to be valid", got)
			}
		}
	}
}

func TestComponentKind_String(t *testing.T) {
	for _, kind := range []ComponentKind{
		ComponentKindParam,
		ComponentKindConstraint,
		ComponentKindMenu,
		ComponentKindCommand,
		ComponentKindLanguagePack,
		ComponentKindUnused,
		ComponentKind(999),
	} {
		exp := protos.GetComponentPayload_ComponentKind(kind).String()
		if got := kind.String(); got != exp {
			t.Errorf("expected %v.String to be %v, got %v", kind, exp, got)
		}
	}
}

func TestDeviceComponent_Wire(t *testing.T) {
	device, err := NewDevice(1).Build()
	if err != nil {
		t.Fatalf("NewDevice(1).Build() failed: %v", err)
	}
	chunk := DeviceComponentOfDevice(device)
	wire := chunk.Wire()
	if wire != chunk.Proto {
		t.Errorf("expected Wire() to return the underlying proto, got %v", wire)
	}
}

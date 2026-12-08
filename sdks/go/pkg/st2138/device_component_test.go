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
 * @brief Tests for DeviceComponent chunk constructors.
 * @file device_component_test.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package st2138

import (
	"testing"

	"github.com/rossvideo/catena/sdks/go/pkg/protos"
)

func TestComponentDevice(t *testing.T) {
	device, err := NewDevice(3).Build()
	if err != nil {
		t.Fatalf("NewDevice(3).Build() failed: %v", err)
	}
	chunk := ComponentDevice(&device)

	got := chunk.Proto.GetDevice()
	if got != device.Proto {
		t.Errorf("expected the chunk to reference the device's proto, got %v", got)
	}
	if got.GetSlot() != 3 {
		t.Errorf("expected slot 3, got %d", got.GetSlot())
	}
}

func TestComponentDevice_Nil(t *testing.T) {
	chunk := ComponentDevice(nil)
	if _, ok := chunk.Proto.GetKind().(*protos.DeviceComponent_Device); !ok {
		t.Errorf("expected a Device-kind chunk, got %v", chunk.Proto.GetKind())
	}
	if chunk.Proto.GetDevice() != nil {
		t.Errorf("expected nil device, got %v", chunk.Proto.GetDevice())
	}
}

func TestComponentParam(t *testing.T) {
	param, err := NewParamInt32(42).Build()
	if err != nil {
		t.Fatalf("NewParamInt32(42).Build() failed: %v", err)
	}
	chunk := ComponentParam("brightness", &param)

	component := chunk.Proto.GetParam()
	if component.GetOid() != "brightness" {
		t.Errorf("expected oid 'brightness', got %q", component.GetOid())
	}
	if component.GetParam() != param.Proto {
		t.Errorf("expected the chunk to reference the param's proto, got %v", component.GetParam())
	}
}

func TestComponentConstraint(t *testing.T) {
	constraint, err := NewConstraintInt32Range(0, 100, 1).Build()
	if err != nil {
		t.Fatalf("NewConstraintInt32Range(0, 100, 1).Build() failed: %v", err)
	}
	chunk := ComponentConstraint("range", &constraint)

	component := chunk.Proto.GetSharedConstraint()
	if component.GetOid() != "range" {
		t.Errorf("expected oid 'range', got %q", component.GetOid())
	}
	if component.GetConstraint() != constraint.Proto {
		t.Errorf("expected the chunk to reference the constraint's proto, got %v", component.GetConstraint())
	}
}

func TestComponentMenu(t *testing.T) {
	menu, err := NewMenu().WithParamOids("brightness").Build()
	if err != nil {
		t.Fatalf("NewMenu().WithParamOids('brightness').Build() failed: %v", err)
	}
	chunk := ComponentMenu("status/main", &menu)

	component := chunk.Proto.GetMenu()
	if component.GetOid() != "status/main" {
		t.Errorf("expected oid 'status/main', got %q", component.GetOid())
	}
	if component.GetMenu() != menu.Proto {
		t.Errorf("expected the chunk to reference the menu's proto, got %v", component.GetMenu())
	}
}

func TestComponentCommand(t *testing.T) {
	command, err := NewParamEmpty().Build()
	if err != nil {
		t.Fatalf("NewParamEmpty().Build() failed: %v", err)
	}
	chunk := ComponentCommand("reset", &command)

	component := chunk.Proto.GetCommand()
	if component.GetOid() != "reset" {
		t.Errorf("expected oid 'reset', got %q", component.GetOid())
	}
	if component.GetCommand() != command.Proto {
		t.Errorf("expected the chunk to reference the command's proto, got %v", component.GetCommand())
	}
}

func TestComponentLanguagePack(t *testing.T) {
	chunk := ComponentLanguagePack("en", "English", map[string]string{"greeting": "Hello"})

	component := chunk.Proto.GetLanguagePack()
	if component.GetLanguage() != "en" {
		t.Errorf("expected language 'en', got %q", component.GetLanguage())
	}
	pack := component.GetLanguagePack()
	if pack.GetName() != "English" {
		t.Errorf("expected pack name 'English', got %q", pack.GetName())
	}
	if pack.GetWords()["greeting"] != "Hello" {
		t.Errorf("expected greeting 'Hello', got %q", pack.GetWords()["greeting"])
	}
}

func TestComponentResponseConstructors(t *testing.T) {
	param, err := NewParamInt32(42).Build()
	if err != nil {
		t.Fatalf("NewParamInt32(42).Build() failed: %v", err)
	}
	paramResp := ComponentResponseParam("brightness", &param)
	if got := paramResp.Proto.GetParam(); got.GetOid() != "brightness" || got.GetParam() != param.Proto {
		t.Errorf("param response = %+v", got)
	}

	constraint, err := NewConstraintInt32Range(0, 100, 1).Build()
	if err != nil {
		t.Fatalf("NewConstraintInt32Range(0, 100, 1).Build() failed: %v", err)
	}
	constraintResp := ComponentResponseConstraint("range", &constraint)
	if got := constraintResp.Proto.GetSharedConstraint(); got.GetOid() != "range" || got.GetConstraint() != constraint.Proto {
		t.Errorf("constraint response = %+v", got)
	}

	menu, err := NewMenu().WithParamOids("brightness").Build()
	if err != nil {
		t.Fatalf("NewMenu().WithParamOids('brightness').Build() failed: %v", err)
	}
	menuResp := ComponentResponseMenu("status/main", &menu)
	if got := menuResp.Proto.GetMenu(); got.GetOid() != "status/main" || got.GetMenu() != menu.Proto {
		t.Errorf("menu response = %+v", got)
	}

	command, err := NewParamEmpty().Build()
	if err != nil {
		t.Fatalf("NewParamEmpty().Build() failed: %v", err)
	}
	commandResp := ComponentResponseCommand("reset", &command)
	if got := commandResp.Proto.GetCommand(); got.GetOid() != "reset" || got.GetCommand() != command.Proto {
		t.Errorf("command response = %+v", got)
	}

	packResp := ComponentResponseLanguagePack("en", "English", map[string]string{"greeting": "Hello"})
	pack := packResp.Proto.GetLanguagePack()
	if pack.GetLanguage() != "en" || pack.GetLanguagePack().GetName() != "English" || pack.GetLanguagePack().GetWords()["greeting"] != "Hello" {
		t.Errorf("language pack response = %+v", pack)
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
	chunk := ComponentDevice(&device)
	wire := chunk.Wire()
	if wire != chunk.Proto {
		t.Errorf("expected Wire() to return the underlying proto, got %v", wire)
	}
}

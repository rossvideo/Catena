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
 * @brief DeviceComponent chunk type for streamed DeviceRequest responses.
 * @file device_component.go
 * @copyright Copyright © 2026 Ross Video Ltd
 */

package st2138

import (
	"google.golang.org/protobuf/proto"

	"github.com/rossvideo/catena/sdks/go/pkg/protos"
)

// DeviceComponent wraps protos.DeviceComponent, one chunk of a streamed
// DeviceRequest response. A small device model is typically sent as a single
// Device chunk; a large one may be broken into a Device skeleton followed by
// Component chunks that fill in the pieces. Build one with DeviceComponentOf
// or DeviceComponentOfDevice. Proto is the underlying proto message; it may be
// read or replaced directly.
type DeviceComponent struct {
	Proto *protos.DeviceComponent
}

// Ensure DeviceComponent can be streamed as a Message.
var _ Message = DeviceComponent{}

// Wire returns the underlying protos.DeviceComponent as the streamed chunk's
// wire representation.
func (c DeviceComponent) Wire() proto.Message {
	return c.Proto
}

// ComponentKind identifies which device component GetComponent should return.
// Mirrors protos.GetComponentPayload_ComponentKind for convenience.
type ComponentKind protos.GetComponentPayload_ComponentKind

// ComponentKind constants matching the proto enum.
// ComponentKindUnused is not a valid request.
const (
	ComponentKindUnused       ComponentKind = ComponentKind(protos.GetComponentPayload_UNUSED)
	ComponentKindParam        ComponentKind = ComponentKind(protos.GetComponentPayload_PARAM)
	ComponentKindConstraint   ComponentKind = ComponentKind(protos.GetComponentPayload_CONSTRAINT)
	ComponentKindMenu         ComponentKind = ComponentKind(protos.GetComponentPayload_MENU)
	ComponentKindCommand      ComponentKind = ComponentKind(protos.GetComponentPayload_COMMAND)
	ComponentKindLanguagePack ComponentKind = ComponentKind(protos.GetComponentPayload_LANGUAGE_PACK)
)

// IsValid reports whether kind is one of the five addressable
// component kinds. UNUSED and any other value are not valid kinds.
func (ck ComponentKind) IsValid() bool {
	switch ck {
	case ComponentKindParam,
		ComponentKindConstraint,
		ComponentKindMenu,
		ComponentKindCommand,
		ComponentKindLanguagePack:
		return true
	default:
		return false
	}
}

// String returns the string representation of the component kind.
func (ck ComponentKind) String() string {
	return protos.GetComponentPayload_ComponentKind(ck).String()
}

// ComponentResponse wraps protos.ComponentResponse, the unary GetComponent
// result. It is the addressable subset of DeviceComponent: a param, shared
// constraint, menu, command, or language pack. Build one with
// ComponentResponseOf. Proto is the underlying proto message; it may be read
// or replaced directly.
type ComponentResponse struct {
	Proto *protos.ComponentResponse
}

// Component is one addressable piece of a device model: a ParamComponent,
// ConstraintComponent, MenuComponent, CommandComponent, or
// LanguagePackComponent. It is what a GetComponent handler returns and what a
// GetDevice handler streams after the device.
type Component interface {
	// Kind reports which ComponentKind the component is.
	Kind() ComponentKind
	deviceComponent() *protos.DeviceComponent
	componentResponse() *protos.ComponentResponse
}

// ParamComponent is one parameter descriptor. Oid locates the param within
// device["params"] (e.g. "monitor" or "monitor/eq").
type ParamComponent struct {
	Oid   string
	Param Param
}

// ConstraintComponent is one shared constraint. Oid is relative to the
// device's top-level constraints object.
type ConstraintComponent struct {
	Oid        string
	Constraint Constraint
}

// MenuComponent is one menu. Oid identifies the menu relative to the device's
// top-level menu-groups object as "menu-group-name/menu-name", e.g.
// "status/vendor_info".
type MenuComponent struct {
	Oid  string
	Menu Menu
}

// CommandComponent is one command descriptor. Oid locates the command within
// device["commands"].
type CommandComponent struct {
	Oid     string
	Command Param
}

// LanguagePackComponent is one language pack. Language is the language code
// that identifies the pack (e.g. "en").
type LanguagePackComponent struct {
	Language string
	Pack     *protos.LanguagePack
}

var (
	_ Component = ParamComponent{}
	_ Component = ConstraintComponent{}
	_ Component = MenuComponent{}
	_ Component = CommandComponent{}
	_ Component = LanguagePackComponent{}
)

// DeviceComponentOf wraps a component as a DeviceComponent chunk.
// Returns an empty DeviceComponent if c or its internal proto is nil.
func DeviceComponentOf(c Component) DeviceComponent {
	if isNilComponent(c) {
		return DeviceComponent{}
	}
	dc := c.deviceComponent()
	return DeviceComponent{Proto: dc}
}

// DeviceComponentOfDevice wraps a whole device model (or the top-level
// skeleton of one) as a DeviceComponent chunk.
// Returns an empty DeviceComponent if d.Proto is nil.
func DeviceComponentOfDevice(d Device) DeviceComponent {
	if d.Proto == nil {
		return DeviceComponent{}
	}
	return DeviceComponent{
		Proto: &protos.DeviceComponent{
			Kind: &protos.DeviceComponent_Device{Device: d.Proto},
		},
	}
}

// ComponentResponseOf wraps a component as a GetComponent response.
// Returns an empty ComponentResponse if c or its internal proto is nil.
func ComponentResponseOf(c Component) ComponentResponse {
	if isNilComponent(c) {
		return ComponentResponse{}
	}
	cr := c.componentResponse()
	return ComponentResponse{Proto: cr}
}

// Kind returns ComponentKindParam.
func (ParamComponent) Kind() ComponentKind { return ComponentKindParam }

func (c ParamComponent) deviceComponent() *protos.DeviceComponent {
	if c.Param.Proto == nil {
		return nil
	}
	return &protos.DeviceComponent{Kind: &protos.DeviceComponent_Param{Param: c.payload()}}
}

func (c ParamComponent) componentResponse() *protos.ComponentResponse {
	if c.Param.Proto == nil {
		return nil
	}
	return &protos.ComponentResponse{Kind: &protos.ComponentResponse_Param{Param: c.payload()}}
}

func (c ParamComponent) payload() *protos.DeviceComponent_ComponentParam {
	return &protos.DeviceComponent_ComponentParam{Oid: c.Oid, Param: c.Param.Proto}
}

// Kind returns ComponentKindConstraint.
func (ConstraintComponent) Kind() ComponentKind { return ComponentKindConstraint }

func (c ConstraintComponent) deviceComponent() *protos.DeviceComponent {
	if c.Constraint.Proto == nil {
		return nil
	}
	return &protos.DeviceComponent{Kind: &protos.DeviceComponent_SharedConstraint{SharedConstraint: c.payload()}}
}

func (c ConstraintComponent) componentResponse() *protos.ComponentResponse {
	if c.Constraint.Proto == nil {
		return nil
	}
	return &protos.ComponentResponse{Kind: &protos.ComponentResponse_SharedConstraint{SharedConstraint: c.payload()}}
}

func (c ConstraintComponent) payload() *protos.DeviceComponent_ComponentConstraint {
	return &protos.DeviceComponent_ComponentConstraint{Oid: c.Oid, Constraint: c.Constraint.Proto}
}

// Kind returns ComponentKindMenu.
func (MenuComponent) Kind() ComponentKind { return ComponentKindMenu }

func (c MenuComponent) deviceComponent() *protos.DeviceComponent {
	if c.Menu.Proto == nil {
		return nil
	}
	return &protos.DeviceComponent{Kind: &protos.DeviceComponent_Menu{Menu: c.payload()}}
}

func (c MenuComponent) componentResponse() *protos.ComponentResponse {
	if c.Menu.Proto == nil {
		return nil
	}
	return &protos.ComponentResponse{Kind: &protos.ComponentResponse_Menu{Menu: c.payload()}}
}

func (c MenuComponent) payload() *protos.DeviceComponent_ComponentMenu {
	return &protos.DeviceComponent_ComponentMenu{Oid: c.Oid, Menu: c.Menu.Proto}
}

// Kind returns ComponentKindCommand.
func (CommandComponent) Kind() ComponentKind { return ComponentKindCommand }

func (c CommandComponent) deviceComponent() *protos.DeviceComponent {
	if c.Command.Proto == nil {
		return nil
	}
	return &protos.DeviceComponent{Kind: &protos.DeviceComponent_Command{Command: c.payload()}}
}

func (c CommandComponent) componentResponse() *protos.ComponentResponse {
	if c.Command.Proto == nil {
		return nil
	}
	return &protos.ComponentResponse{Kind: &protos.ComponentResponse_Command{Command: c.payload()}}
}

func (c CommandComponent) payload() *protos.DeviceComponent_ComponentCommand {
	return &protos.DeviceComponent_ComponentCommand{Oid: c.Oid, Command: c.Command.Proto}
}

// Kind returns ComponentKindLanguagePack.
func (LanguagePackComponent) Kind() ComponentKind { return ComponentKindLanguagePack }

func (c LanguagePackComponent) deviceComponent() *protos.DeviceComponent {
	if c.Pack == nil {
		return nil
	}
	return &protos.DeviceComponent{Kind: &protos.DeviceComponent_LanguagePack{LanguagePack: c.payload()}}
}

func (c LanguagePackComponent) componentResponse() *protos.ComponentResponse {
	if c.Pack == nil {
		return nil
	}
	return &protos.ComponentResponse{Kind: &protos.ComponentResponse_LanguagePack{LanguagePack: c.payload()}}
}

func (c LanguagePackComponent) payload() *protos.DeviceComponent_ComponentLanguagePack {
	return &protos.DeviceComponent_ComponentLanguagePack{Language: c.Language, LanguagePack: c.Pack}
}

func isNilComponent(c Component) bool {
	if c == nil {
		return true
	}
	switch v := c.(type) {
	case *ParamComponent:
		return v == nil
	case *ConstraintComponent:
		return v == nil
	case *MenuComponent:
		return v == nil
	case *CommandComponent:
		return v == nil
	case *LanguagePackComponent:
		return v == nil
	default:
		return false
	}
}

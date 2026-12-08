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
 * @brief Validation for values constrained by the ST 2138 device schema.
 * @file validate.go
 * @copyright Copyright © 2026 Ross Video Ltd
 * @author Omar Shah (omar.shah@rossvideo.com)
 * @date 2026-10-09
 */

package catena

//go:generate go run ./internal/schemagen

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/rossvideo/catena/sdks/go/pkg/st2138"
)

var (
	fqoidRegexp        = regexp2.MustCompile(fqoidPattern, regexp2.ECMAScript)
	languageCodeRegexp = regexp2.MustCompile(languageCodePattern, regexp2.ECMAScript)
)

func ValidateSlot(slot uint32) (uint16, StatusResult) {
	if slot > uint32(math.MaxUint16) {
		return 0, StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("invalid slot number: %d", slot))

	}
	return uint16(slot), StatusWithCode(StatusCodeOk, "")
}

func ValidateSlotString(slot string) (uint16, StatusResult) {

	if slot == "" {
		return 0, StatusWithCode(StatusCodeInvalidArgument, "slot is required")
	}

	slotInt, err := strconv.ParseUint(slot, 10, 32)
	if err != nil {
		return 0, StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("invalid slot string: %s", slot))
	}
	return ValidateSlot(uint32(slotInt))
}

// ValidateRequestStart parses the value of the Request-Start metadata: a
// non-negative base-10 integer of milliseconds since the Unix epoch. It returns
// the corresponding time and Ok, or the zero time and
// StatusCodeInvalidArgument when the value is empty, non-numeric, overflows
// int64, or is negative.
func ValidateRequestStart(value string) (time.Time, StatusResult) {
	if value == "" {
		return time.Time{}, StatusWithCode(StatusCodeInvalidArgument, "request-start is required")
	}

	millis, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return time.Time{}, StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("invalid request-start: %s", value))
	}
	if millis < 0 {
		return time.Time{}, StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("request-start must not be negative: %s", value))
	}
	return time.UnixMilli(millis), StatusWithCode(StatusCodeOk, "")
}

// ValidateDetailLevel reports whether level is a defined DetailLevel value.
// Values such as UNSET are valid and are returned unchanged by the caller.
func ValidateDetailLevel(level st2138.DetailLevel) StatusResult {
	if !st2138.IsValidDetailLevel(level) {
		return StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("invalid detail level: %d", int32(level)))
	}
	return StatusWithCode(StatusCodeOk, "")
}

// ValidateDetailLevelString parses s as a detail level name (e.g. "MINIMAL") or
// integer (e.g. "2") and validates it, for use with the REST Detail-Level
// header. On error the returned DetailLevel is the zero value, mirroring
// ValidateSlotString.
func ValidateDetailLevelString(s string) (st2138.DetailLevel, StatusResult) {
	level, err := st2138.ParseDetailLevel(s)
	if err != nil {
		return 0, StatusWithCode(StatusCodeInvalidArgument, fmt.Sprintf("invalid detail level string: %s", s))
	}
	return level, StatusWithCode(StatusCodeOk, "")
}

// ValidateFqoid reports whether fqoid matches fqoidPattern. An empty string is
// reported separately: proto3 delivers an omitted oid as "", and the spec
// requires the field.
func ValidateFqoid(fqoid string) StatusResult {
	if fqoid == "" {
		return StatusWithCode(StatusCodeInvalidArgument, "fqoid is required")
	}
	matched, err := fqoidRegexp.MatchString(fqoid)
	if err != nil || !matched {
		return StatusWithCode(StatusCodeInvalidArgument, "invalid fqoid: "+fqoid)
	}
	return StatusWithCode(StatusCodeOk, "")
}

// ValidateSubscribedOids reports whether subscribedOids is a list of valid fqoids.
// TODO: Subscribed OIDs currently do not have a regex, so we just return Ok for now.
// Implement this when the spec is updated.
func ValidateSubscribedOids(subscribedOids []string) StatusResult {
	return StatusWithCode(StatusCodeOk, "")
}

// ValidateLanguageCode reports whether languageCode matches languageCodePattern.
// An empty string is reported separately: proto3 delivers an omitted language
// code as "", and the spec requires the field.
func ValidateLanguageCode(languageCode string) StatusResult {
	if languageCode == "" {
		return StatusWithCode(StatusCodeInvalidArgument, "language code is required")
	}
	matched, err := languageCodeRegexp.MatchString(languageCode)
	if err != nil || !matched {
		return StatusWithCode(StatusCodeInvalidArgument, "invalid language code: "+languageCode)
	}
	return StatusWithCode(StatusCodeOk, "")
}

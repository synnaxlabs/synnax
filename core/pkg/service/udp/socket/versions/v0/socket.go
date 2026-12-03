// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds version 0 of the stored UDP socket format, the current one.
package v0

import "github.com/synnaxlabs/x/validate"

// ValidateLocal returns a validation error when s has neither a local port nor a
// remote.
func (s Socket) ValidateLocal() error {
	v := validate.New("socket")
	v.Ternary(
		"local.port",
		s.Local.Port == nil && s.Remote == nil,
		"required when the socket has no remote",
	)
	return v.Error()
}

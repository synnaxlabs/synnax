// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a stored Arc. Migrations read it to
// upgrade stored Arcs.
package v0

import (
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/vmihailenco/msgpack/v5"
)

// DecodeMsgpack implements msgpack.CustomDecoder, supporting both legacy uppercase Go
// field name "Running" and new lowercase msgpack tag "running" for backward
// compatibility.
func (s *StatusDetails) DecodeMsgpack(dec *msgpack.Decoder) error {
	type alias StatusDetails
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	if err := xmsgpack.Unmarshal(raw, (*alias)(s)); err != nil {
		return err
	}
	if !s.Running {
		var legacy struct{ Running bool }
		if err := xmsgpack.Unmarshal(raw, &legacy); err != nil {
			return err
		}
		s.Running = legacy.Running
	}
	return nil
}

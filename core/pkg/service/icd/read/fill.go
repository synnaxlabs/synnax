// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
)

// Fill gives each field of rm, a read of msg, the channel that held returns for the
// JSON pointer of the field, by the rules of config.Filler.Take. A field that rm does
// not bind gets a disabled binding, since its channel shows that a person switched it
// off. Fill leaves out the time field and a message that is not JSON. It reports
// whether it changed rm. disabled and used are as in Take.
func Fill(
	rm *icd.ReadMessage,
	msg icd.Message,
	held func(pointer string) channel.Key,
	f config.Filler,
	disabled bool,
	used set.Set[channel.Key],
) bool {
	p, ok := msg.Payload.Variant.(icd.JSONPayload)
	if !ok {
		return false
	}
	fields := fieldsOf(msg.Payload)
	filled := false
	for _, jf := range p.Fields {
		key := jf.Base().Key
		if rm.Time != nil && *rm.Time == key {
			continue
		}
		ch := held(jf.Base().Pointer)
		names := func(b icd.ReadBinding) bool { return b.Field == key }
		if i := slices.IndexFunc(rm.Bindings, names); i >= 0 {
			b := &rm.Bindings[i]
			accepts := boundField{field: fields[key], binding: *b}.accepts()
			if f.Take(&b.Channel, ch, accepts, disabled, used) {
				filled = true
			}
			continue
		}
		if slices.ContainsFunc(rm.DisabledBindings, names) {
			continue
		}
		off := icd.ReadBinding{Field: key}
		accepts := boundField{field: fields[key]}.accepts()
		if f.Take(&off.Channel, ch, accepts, true, used) {
			rm.DisabledBindings = append(rm.DisabledBindings, off)
			filled = true
		}
	}
	return filled
}

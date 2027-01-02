// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/validate"
)

// Replace gives the device stored under key the hardware of the device stored under
// replacement, then deletes the replacement. The device under key keeps its key, name,
// and tasks. It moves to the chassis of the replacement, and keeps its group only when
// that is the chassis it was in. Replace returns an error wrapping query.ErrNotFound
// when either device does not exist, a validation error when the two are the same
// device or differ in rack, and a gorp.RestrictError when a task uses the replacement.
// It does not check that the tasks fit another model: move.Writer.Refit does.
func (w Writer) Replace(ctx context.Context, key, replacement Key) error {
	old, err := w.retrieve(ctx, key)
	if err != nil {
		return err
	}
	next, err := w.retrieve(ctx, replacement)
	if err != nil {
		return err
	}
	v := validate.New()
	v.Ternary("replacement", key == replacement, "must be another device")
	v.Ternaryf(
		"replacement", next.Rack != old.Rack,
		"%s must be on the same rack as %s", next.Name, old.Name,
	)
	if err := v.Error(); err != nil {
		return err
	}
	// No two devices share a serial number, so the replacement goes first.
	if err := w.Delete(ctx, replacement); err != nil {
		return err
	}
	acts := []Action{
		newOptionalAction("serial", next.Serial),
		newSetAction("model", next.Model),
		newSetAction("resource_name", next.ResourceName),
		newSetAction("alias", next.Alias),
		newOptionalAction("chassis", next.Chassis),
	}
	// The ports of another model are not the ones of the replacement.
	if next.Hardware != nil || next.Model != old.Model {
		acts = append(acts, newOptionalAction("hardware", next.Hardware))
	}
	return w.Apply(ctx, key, acts...)
}

func (w Writer) retrieve(ctx context.Context, key Key) (*Device, error) {
	var d *Device
	err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Device](key)).
		Entry(&d).
		Exec(ctx, w.tx)
	return d, err
}

// newOptionalAction returns the action that sets field to value, or clears it when
// value is nil.
func newOptionalAction[T any](field string, value *T) Action {
	if value == nil {
		return newSetAction(field, nil)
	}
	return newSetAction(field, *value)
}

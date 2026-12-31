// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/validate"
)

// Replace gives the slave stored under key the module of the slave stored under
// replacement, then deletes the replacement. The slave under key keeps its key, name,
// group, and tasks. The bus order of the master still holds the replacement:
// ethercat.Service.Replace writes it. Replace returns an error wrapping
// query.ErrNotFound when either slave does not exist, a validation error when the two
// are the same slave or differ in vendor, product, or master, and a gorp.RestrictError
// when a task uses the replacement.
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
	// A slave on its other bus port gives another revision, so the revision can differ.
	v.Ternaryf(
		"replacement",
		next.VendorID != old.VendorID || next.ProductCode != old.ProductCode,
		"%s must be the same model as %s", next.Name, old.Name,
	)
	v.Ternaryf(
		"replacement", next.Master != old.Master,
		"%s must be on the same bus as %s", next.Name, old.Name,
	)
	if err := v.Error(); err != nil {
		return err
	}
	if err := w.Delete(ctx, replacement); err != nil {
		return err
	}
	acts := []Action{
		newSetAction("serial", next.Serial),
		newSetAction("revision", next.Revision),
		newSetAction("pdos", next.PDOs),
		newSetAction("op_modes", next.OpModes),
		newSetAction("switched_at", nil),
	}
	if next.SwitchedAt != nil {
		acts = append(acts, newSetAction("switched_at", *next.SwitchedAt))
	}
	if next.Settings != nil {
		acts = append(acts, newSetAction("settings", *next.Settings))
	}
	return w.Apply(ctx, key, acts...)
}

func newSetAction(field string, value any) Action {
	return NewSetAction(SetPayload{Path: []string{field}, Value: value})
}

func (w Writer) retrieve(ctx context.Context, key Key) (*Slave, error) {
	var sl *Slave
	err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Slave](key)).
		Entry(&sl).
		Exec(ctx, w.tx)
	return sl, err
}

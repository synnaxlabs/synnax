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
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// handleSource returns the source of the handle of d: its alias, or its name when a
// person gave it one or NI MAX has no alias. When another record has that handle, the
// name of its rack goes after it. When the handle of its chassis has the name of the
// rack, that of d has it too, so the two stay together.
func handleSource(
	ctx context.Context,
	tx gorp.Tx,
	d *Device,
) (group.HandleSource, error) {
	source, err := hardware.HandleSource(
		ctx, tx, d.Rack, chassis.HandleText(d.Name, d.Model, d.Alias),
	)
	if err != nil || d.Chassis == nil || source.IfTaken == "" {
		return source, err
	}
	reader := gorp.WrapReader[chassis.Key, *chassis.Chassis](tx)
	c, err := reader.Get(ctx, *d.Chassis)
	if err != nil {
		// The store refuses a device whose chassis does not exist, and names the field.
		return source, errors.Skip(err, query.ErrNotFound)
	}
	held, err := chassis.HandleSource(ctx, tx, c)
	if err != nil {
		return group.HandleSource{}, err
	}
	if c.Handle == held.Clashed(resource.TypeNIChassis) {
		return group.HandleSource{Text: source.Clashed(resource.TypeNIDevice)}, nil
	}
	return source, nil
}

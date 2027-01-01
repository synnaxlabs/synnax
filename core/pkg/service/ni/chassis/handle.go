// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
)

// HandleSource returns the source of the handle of c: its alias, or its name when a
// person gave it one or NI MAX has no alias. When another record has that handle, the
// name of its rack goes after it.
func HandleSource(
	ctx context.Context,
	snap gorp.Snapshot,
	c *Chassis,
) (group.HandleSource, error) {
	return hardware.HandleSource(
		ctx,
		snap,
		c.Rack,
		HandleText(c.Name, c.Model, c.Alias),
	)
}

// HandleText returns the text that names NI hardware with name, model, and alias: the
// alias when name is the one that a scan gives, else name.
func HandleText(name, model, alias string) string {
	name = hardware.ScannedName(name)
	if alias != "" && name == "NI "+model {
		return alias
	}
	return name
}

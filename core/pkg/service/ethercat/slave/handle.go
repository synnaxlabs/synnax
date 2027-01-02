// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// handleSource returns the source of the handle of s: the handle of its master, then
// its name.
func handleSource(
	ctx context.Context,
	snap gorp.Snapshot,
	s *Slave,
) (group.HandleSource, error) {
	source := group.HandleSource{Text: hardware.ScannedName(s.Name)}
	reader := gorp.WrapReader[master.Key, *master.Master](snap)
	m, err := reader.Get(ctx, s.Master)
	if err != nil {
		// The store refuses a slave whose master does not exist, and names the field.
		return source, errors.Skip(err, query.ErrNotFound)
	}
	source.Text = m.Handle + " " + source.Text
	return source, nil
}

// busPlaces returns, for each slave on the bus of a stored master, the text that orders
// it by rack, then by master, then by its place on the bus.
func busPlaces(ctx context.Context, tx gorp.Tx) (places map[Key]string, err error) {
	reader := gorp.WrapReader[master.Key, *master.Master](tx)
	masters, closer, err := reader.OpenNexter(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, closer.Close()) }()
	places = make(map[Key]string)
	for m := range masters {
		for i, key := range m.Slaves {
			places[key] = hardware.HandleOrder(m.Rack, fmt.Sprintf("%s %05d", m.Key, i))
		}
	}
	return places, nil
}

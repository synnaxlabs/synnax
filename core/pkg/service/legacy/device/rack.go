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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
)

// RackOf returns the rack of target: the rack field of a device, or the rack that any
// other record holds a Place link to. It returns false when target sits on no rack.
func (s *Service) RackOf(
	ctx context.Context,
	tx gorp.Tx,
	target gorp.Target,
) (rack.Key, bool, error) {
	if target.Table != tableName {
		return rack.Of(ctx, tx, target)
	}
	var d Device
	err := s.NewRetrieve().Where(MatchKeys(target.Key)).Entry(&d).Exec(ctx, tx)
	return d.Rack, err == nil, err
}

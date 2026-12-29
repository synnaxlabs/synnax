// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import "context"

// Look does what a working task does after a change of a channel.
func (f *Factory) Look(ctx context.Context, cfg Config) (int, error) {
	p, err := f.cfg.newPlacement(ctx, cfg, "x")
	if err != nil {
		return 0, err
	}
	p.isSame(p)
	p.isNamed(p)
	return len(p.here), nil
}

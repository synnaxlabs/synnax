// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	"github.com/synnaxlabs/x/set"
)

// ClearX removes the x1 channel of each line plot that has one of channels there, so
// that its lines plot against time. A time axis keeps its mode and its bounds, and each
// line keeps its style. A y-axis keeps its channels. ClearX broadcasts no action, so
// only a migration calls it.
func (w Writer) ClearX(ctx context.Context, channels channel.Keys) error {
	if len(channels) == 0 {
		return nil
	}
	cleared := set.New(channels...)
	return w.table.NewUpdate().
		Where(gorp.Match(func(_ gorp.Context, p *LinePlot) (bool, error) {
			return p.Channels.X1 != nil && cleared.Contains(*p.Channels.X1), nil
		})).
		ChangeErr(func(_ gorp.Context, p *LinePlot) (*LinePlot, error) {
			clearX(p)
			next, _, err := w.synced(ctx, *p, true)
			return &next, err
		}).
		Exec(ctx, w.tx)
}

// clearRetiredX clears the x1 channel of p when it is an index channel that no longer
// times its channels.
func clearRetiredX(ctx context.Context, snap gorp.Snapshot, p *LinePlot) error {
	if p.Channels.X1 == nil {
		return nil
	}
	clocks, err := channel.RetiredClocks(ctx, snap)
	if err != nil {
		return err
	}
	if _, ok := clocks[*p.Channels.X1]; ok {
		clearX(p)
	}
	return nil
}

// clearX removes the x1 channel of p, so that its lines plot against time.
func clearX(p *LinePlot) {
	p.Channels.X1 = nil
	p.Lines = v11.ReconcileLines(p.Key, p.Channels, p.Lines)
}

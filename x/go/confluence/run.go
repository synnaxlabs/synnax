// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence

import "context"

// Runner is a segment that runs until its inputs close or ctx ends. It closes its
// outputs on return.
type Runner interface {
	Run(ctx context.Context) error
}

// rangeOutlet calls f for each value of ch until ch closes, f fails, or ctx ends.
func rangeOutlet[V Value](
	ctx context.Context,
	ch <-chan V,
	f func(context.Context, V) error,
) error {
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case v, ok := <-ch:
			if !ok {
				return nil
			}
			if err := f(ctx, v); err != nil {
				return err
			}
		}
	}
}

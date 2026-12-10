// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
)

// CancelOnClose returns middleware that cancels the context of each request with cause
// once end closes. A request that the cancel ends returns cause.
func CancelOnClose(end <-chan struct{}, cause error) freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		dCtx, cancel := context.WithCancelCause(ctx.Context)
		defer cancel(nil)
		go func() {
			select {
			case <-end:
				cancel(cause)
			case <-dCtx.Done():
			}
		}()
		ctx.Context = dCtx
		oCtx, err := next(ctx)
		if c := context.Cause(dCtx); errors.Is(c, cause) {
			return oCtx, c
		}
		return oCtx, err
	})
}

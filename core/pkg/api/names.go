// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api

import (
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
)

// channelNamesMiddleware names the channels in the error of a request, for each channel
// the caller can retrieve.
func channelNamesMiddleware(namer *apichannel.Namer) freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		oCtx, err := next(ctx)
		if err == nil {
			return oCtx, nil
		}
		return oCtx, namer.Name(ctx, auth.GetSubject(ctx), err)
	})
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type calculationUpdaterTransform struct {
	confluence.LinearTransform[Request, framer.StreamerRequest]
	calcManager *calculation.RequestManager
	// validate checks the keys of a request.
	validate func(context.Context, channel.Keys) error
	// stage takes the keys of each request before the distribution streamer does.
	stage func(channel.Keys)
	alamos.Instrumentation
}

var _ confluence.Segment[Request, framer.StreamerRequest] = &calculationUpdaterTransform{}

func (t *calculationUpdaterTransform) transform(
	ctx context.Context,
	req Request,
) (framer.StreamerRequest, bool, error) {
	v := validate.New()
	validateUntimed(v, req.Keys, req.UntimedKeys)
	v.Exec(req.Units.Validate)
	if err := v.Error(); err != nil {
		return framer.StreamerRequest{}, false, err
	}
	if err := t.validate(ctx, req.Keys); err != nil {
		return framer.StreamerRequest{}, false, err
	}
	if err := t.calcManager.Set(ctx, req.Keys); err != nil {
		t.L.Error("failed to update calculated channels", zap.Error(err))
	}
	t.stage(req.Keys)
	return framer.StreamerRequest{
		Keys:         req.Keys,
		UntimedKeys:  req.UntimedKeys,
		AckRequested: req.AckRequested,
		Units:        req.Units,
	}, true, nil
}

func (t *calculationUpdaterTransform) Flow(
	ctx signal.Context,
	opts ...confluence.Option,
) {
	t.LinearTransform.Flow(ctx, append(opts, confluence.Defer(t.closeCalculations))...)
}

// Run implements confluence.Runner. It closes the calculations on return.
func (t *calculationUpdaterTransform) Run(ctx context.Context) error {
	defer t.closeCalculations()
	return t.LinearTransform.Run(ctx)
}

func (t *calculationUpdaterTransform) closeCalculations() {
	if err := t.calcManager.Close(); err != nil {
		t.L.Error("failed to close calculation", zap.Error(err))
	}
}

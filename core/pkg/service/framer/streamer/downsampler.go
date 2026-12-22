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

	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/stride"
	"github.com/synnaxlabs/x/confluence"
)

type downsampler struct {
	confluence.LinearTransform[Response, Response]
	sampler *stride.Sampler
}

func newDownsampler(cfg Config) responseSegment {
	d := &downsampler{sampler: stride.New(cfg.DownsampleFactor, nil)}
	d.Transform = d.transform
	return d
}

func (d *downsampler) transform(
	_ context.Context,
	in Response,
) (out Response, ok bool, err error) {
	hadData := in.Frame.HasData()
	in.Frame = d.sampler.Sample(in.Frame)
	// A frame whose samples all lie off the downsampling grid carries nothing to send.
	if hadData && !in.Frame.HasData() {
		return in, false, nil
	}
	return in, true, nil
}

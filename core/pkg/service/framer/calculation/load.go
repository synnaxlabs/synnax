// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

// load returns the last stored samples of ch with their stamps, for a live join to hold
// at its open. A virtual channel stores none.
func (s *Service) load(
	ctx context.Context,
	ch channel.Channel,
) (data, time telem.Series, err error) {
	if ch.Virtual {
		return data, time, nil
	}
	fr, err := calculation.LastSamples(ctx, s.cfg.Framer, channel.Keys{ch.Key()})
	if err != nil {
		return data, time, err
	}
	return flatten(fr.Get(ch.Key())), flatten(fr.Get(ch.Index())), nil
}

// flatten returns the samples of m in one series, with the alignment of its first.
func flatten(m telem.MultiSeries) telem.Series {
	if len(m.Series) == 0 {
		return telem.Series{}
	}
	s := m.Series[0]
	if len(m.Series) > 1 {
		s.Data, s.TimeRange = m.Data(), m.TimeRange()
	}
	return s
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// TimesWithDataRequest requests the time ranges that a channel holds stored samples
// for.
type TimesWithDataRequest struct {
	// Key is the key of the channel. It cannot be a calculated channel, which stores no
	// samples.
	Key channel.Key `json:"key"`
	// Bounds is the time range to look in.
	Bounds telem.TimeRange `json:"bounds"`
}

// TimesWithDataResponse holds the time ranges that a channel holds stored samples for.
type TimesWithDataResponse struct {
	// TimeRanges holds the time ranges in time order, cut to the bounds of the request,
	// with none that overlap or touch. It is empty when the channel stores nothing in
	// the bounds.
	TimeRanges []telem.TimeRange `json:"time_ranges"`
}

// TimesWithData returns the time ranges in the bounds of req that its channel holds
// stored samples for. The caller needs the access that a read of the channel needs.
func (s *Service) TimesWithData(
	ctx context.Context,
	req TimesWithDataRequest,
) (TimesWithDataResponse, error) {
	keys := channel.Keys{req.Key}
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.enforceRetrieve(
			ctx,
			snap,
			auth.GetSubject(ctx),
			keys,
		); err != nil {
			return err
		}
		var ch channel.Channel
		if err := s.cfg.Channel.NewRetrieve().
			Entry(&ch).
			Where(channel.MatchKeys(keys...)).
			Exec(ctx, snap); err != nil {
			return err
		}
		calculated, err := s.cfg.Calculation.Outputs(ctx, snap, keys...)
		if err != nil || len(calculated) == 0 {
			return err
		}
		return validate.PathedError(
			errors.Wrap(
				validate.ErrValidation,
				"a calculated channel stores no samples",
			),
			"key",
		)
	}); err != nil {
		return TimesWithDataResponse{}, err
	}
	ranges, err := s.cfg.Channel.TimesWithData(ctx, req.Key, req.Bounds)
	if err != nil {
		return TimesWithDataResponse{}, err
	}
	return TimesWithDataResponse{TimeRanges: ranges}, nil
}

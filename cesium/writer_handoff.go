// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Handoff hands w to the next holder of its clock as a writer of cfg, in a new stretch.
// When cfg writes the keys of w with the same bound, from a start after the samples of
// its open segments, w goes on in place with them, and with no file I/O or sync.
// Otherwise, Handoff closes w and opens a writer of cfg. It fails when w has
// uncommitted samples. On an error, Handoff closes w, and its error names the clock and
// the time range of the samples it dropped. A handoff fails on a start of cfg in stored
// data, as an open does. Handoff fails on the old layout, where each writer of a clock
// stays open. An error that refuses w before the next writer opens or moves is marked
// with ErrHandoffRefused.
func (db *DB) Handoff(
	ctx context.Context,
	w *Writer,
	cfg WriterConfig,
) (_ *Writer, err error) {
	if w.log == nil {
		return nil, errors.Join(errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the old layout hands off no writer",
		), ErrHandoffRefused), w.Close(ctx))
	}
	dropped, uncommitted := w.uncommitted()
	defer func() {
		if err != nil && uncommitted {
			err = errors.Wrapf(
				err,
				"dropped the uncommitted samples of clock %d in %s",
				w.cfg.Clock,
				dropped,
			)
		}
		if err != nil {
			err = errors.Join(err, w.Close(ctx))
		}
	}()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	if err = w.check(); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	if cfg, err = config.New(
		WriterConfig{EnableAutoCommit: new(false)},
		cfg,
	); err != nil {
		return nil, err
	}
	if err = checkHandoff(w, cfg); err != nil {
		return nil, err
	}
	return db.handoffLog(ctx, w, cfg)
}

// checkHandoff returns a validation error for a handoff of w to cfg that changes the
// clock or whether the writer stores samples.
func checkHandoff(w *Writer, cfg WriterConfig) error {
	if cfg.Clock != w.cfg.Clock || !slices.Contains(cfg.Channels, cfg.Clock) {
		return errors.Wrapf(
			validate.ErrValidation,
			"a handoff of the writer of clock %d writes that clock",
			w.cfg.Clock,
		)
	}
	if cfg.Unstored != w.cfg.Unstored {
		return errors.Wrapf(
			validate.ErrValidation,
			"a handoff of the writer of clock %d keeps whether it stores samples",
			w.cfg.Clock,
		)
	}
	return nil
}

// handoffLog breaks the stretch of w, then moves w in place to cfg, or closes w and
// opens a writer of cfg. It fails when w has uncommitted samples, which the pointer log
// layout does not move. It commits nothing, so at a close the samples of a key that the
// last commit of w held drop.
func (db *DB) handoffLog(
	ctx context.Context,
	w *Writer,
	cfg WriterConfig,
) (*Writer, error) {
	if w.log.samples > 0 {
		return nil, errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the pointer log layout does not move uncommitted samples",
		), ErrHandoffRefused)
	}
	if err := w.log.breakStretch(); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	cfg.Channels = lo.Uniq(cfg.Channels)
	if cfg.Bounded == w.cfg.Bounded && w.log.writes(cfg.Channels) {
		start := cfg.Start
		if start.IsZero() {
			start = telem.NewTimeStamp(db.clock.Now())
		}
		moved, err := w.log.handOn(ctx, start, cfg.Holder)
		if err != nil {
			return nil, err
		}
		if moved {
			w.cfg, w.autoCommit = cfg, *cfg.EnableAutoCommit
			return w, nil
		}
	}
	if err := w.Close(ctx); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	return db.OpenWriter(ctx, cfg)
}

// uncommitted returns the time range of the samples that w has not committed, and false
// when it has none.
func (w *Writer) uncommitted() (telem.TimeRange, bool) {
	return telem.TimeRange{Start: w.log.first, End: w.log.end + 1}, w.log.samples > 0
}

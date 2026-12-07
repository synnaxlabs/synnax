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

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Handoff closes w and opens a writer of cfg on the clock of w in its place, in a new
// stretch. It fails when w has uncommitted samples. On an error, Handoff closes w, and
// its error names the clock and the time range of the samples it dropped. A handoff
// fails on a start of cfg in stored data, as an open does. Handoff fails on the old
// layout, where each writer of a clock stays open. An error that refuses w before the
// open of the next writer is marked with ErrHandoffRefused.
func (db *DB) Handoff(
	ctx context.Context,
	w *Writer,
	cfg WriterConfig,
) (_ *Writer, err error) {
	if w.log == nil {
		return nil, errors.Join(errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the old layout hands off no writer",
		), ErrHandoffRefused), w.Close())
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
			err = errors.Join(err, w.Close())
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

// handoffLog ends the stretch of w, closes w, and opens a writer of cfg, which starts a
// new stretch. It fails when w has uncommitted samples, which the pointer log layout
// does not move.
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
	if _, err := w.log.endStretch(ctx, nil); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	if err := w.log.dropKept(); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	if err := w.Close(); err != nil {
		return nil, errors.Mark(err, ErrHandoffRefused)
	}
	return db.OpenWriter(ctx, cfg)
}

// uncommitted returns the time range of the samples that w has not committed, and false
// when it has none.
func (w *Writer) uncommitted() (telem.TimeRange, bool) {
	return telem.TimeRange{Start: w.log.first, End: w.log.end + 1}, w.log.samples > 0
}

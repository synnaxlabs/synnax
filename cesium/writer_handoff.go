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

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Handoff moves every key of the clock of from, with its open segments and the records
// that from has not logged, to to, as one event. Open to with Inheriting, so that the
// claims of from do not refuse its open. Both writers then start a new stretch. to
// claims the moved keys from its start or, when it opened with no start, from its first
// write. A later Sync or Close of to makes the moved records durable, which a Sync or
// Close of from no longer does. A write of a moved key on from fails as a write of a
// key that another writer claims. Handoff fails with a validation error when the
// writers write other clocks, when one of them does not write its clock, or when one
// stores samples and the other does not, and as an open of to does when its start lies
// in the stored data of a moved key. It refuses the move when from has uncommitted
// samples, which the caller commits first, when from is bounded or does not claim every
// one of its keys, when to does not write every key of from or does not claim a key
// that from does not write, when a moved segment holds a sample at or after the start
// of to, or after its open when it has no start, when a writer failed or closed, when a
// writer has several groups, and on the old layout. An error that refuses the move is
// marked with ErrHandoffRefused. Handoff moves nothing on an error, and closes neither
// writer. After a Handoff, to claims every key that it writes. Neither writer may be in
// use during Handoff.
func (db *DB) Handoff(ctx context.Context, from, to *Writer) error {
	from.guard.check()
	to.guard.check()
	if len(from.groups) == 0 || len(to.groups) == 0 {
		return errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"the old layout hands off no writer",
		), ErrHandoffRefused)
	}
	if db.closed.Load() {
		return ErrDBClosed
	}
	if err := errors.Join(from.check(), to.check()); err != nil {
		return errors.Mark(err, ErrHandoffRefused)
	}
	if len(from.groups) > 1 || len(to.groups) > 1 {
		return errors.Mark(errors.Wrap(
			errors.ErrUnsupported,
			"a handoff moves a writer of one group to a writer of one group",
		), ErrHandoffRefused)
	}
	old, next := from.groups[0], to.groups[0]
	if err := checkHandoff(old, next); err != nil {
		return err
	}
	if err := old.checkHandoff(next); err != nil {
		return errors.Mark(err, ErrHandoffRefused)
	}
	moved, err := old.handTo(ctx, next)
	if err != nil || moved {
		return err
	}
	return errors.Mark(errors.Wrapf(
		errors.ErrUnsupported,
		"the writer of clock %d holds a pin, a key that the next writer claims, or a "+
			"segment that does not end before the start of the next writer, or is "+
			"bounded",
		old.clock,
	), ErrHandoffRefused)
}

// checkHandoff returns a validation error for a handoff of from to to that changes the
// clock, or whether the writer stores samples, or that one of them does not write the
// clock.
func checkHandoff(from, to *logWriter) error {
	if to.clock != from.clock || from.stamps != nil ||
		to.stamps != nil {
		return errors.Wrapf(
			validate.ErrValidation,
			"a handoff of the writer of clock %d writes that clock",
			from.clock,
		)
	}
	if to.unstored != from.unstored {
		return errors.Wrapf(
			validate.ErrValidation,
			"a handoff of the writer of clock %d keeps whether it stores samples",
			from.clock,
		)
	}
	return nil
}

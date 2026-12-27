// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import "context"

// UnusedStamps returns, for each of clocks, how many of its stored stamps time no
// stored sample of another key. It counts the durable samples from their records alone,
// in one pass for all of clocks, and reads no sample. A stamp whose data a delete
// removed counts, and so does each stamp of a clock that no key uses. A part that it
// cannot read goes to the error handler, and each clock that the part can name stays
// out of the counts. While the recovery entry of Open is pending, it returns the cause.
// It returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) UnusedStamps(
	ctx context.Context,
	clocks []ChannelKey,
) (map[ChannelKey]int64, error) {
	db.guard.check()
	return unusedStamps(ctx, db.engine, clocks)
}

// CopyUnusedStamps writes each stamp of clock that UnusedStamps counts to the key to,
// in rising order, and returns how many it wrote. The samples of to are their own
// stamps. It writes a stamp that clock holds twice once, and none that a crash of an
// older release left unwritten, so the result can be below the count of UnusedStamps.
// The copy is durable when CopyUnusedStamps returns. With no such stamp, it writes
// nothing.
//
// After an error or a crash, to can hold the first part of the copy. The next call then
// goes on after the last stamp of to, so it writes no stamp twice. It returns an error
// that wraps ErrPartReadFailed when it cannot read a part that can name clock or to,
// one that wraps validate.ErrValidation when to holds samples that are not their own
// stamps, the cause while the recovery entry of Open is pending, ErrDBClosed after
// Close, and the error of ctx when ctx ends first. No writer or delete of clock, of a
// key that it times, or of to can run meanwhile.
func (db *DB) CopyUnusedStamps(
	ctx context.Context,
	clock, to ChannelKey,
) (int64, error) {
	db.guard.check()
	return copyUnusedStamps(ctx, db.writers, clock, to)
}

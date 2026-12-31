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

	"github.com/synnaxlabs/cesium/internal/recovery"
)

// Repair finds the bad frames of the logs of the root dirname on the pointer log
// layout, the extents of those frames that it rebuilds from the segment files, the
// parts that do not read, and the bytes that it cannot place, and hands the report to
// confirm. opts are those of Open. When no head of the root passes its checks, Repair
// rebuilds the state from the parts and the logs, and lists each head and part that it
// does not load. It skips and lists each Seal that breaks a rule, since a Seal adds no
// sample. With no damage before it, any other record that breaks a rule fails the
// repair, with no confirm and no write. A root with a bad frame, a refused Seal, a bad
// part, a bad file, or a buried segment gets the report, also when it opens, and Repair
// writes only when confirm returns true: the unrecovered segment files renamed aside, a
// new log and head, whose header sector is the commit point, then the bad logs and bad
// files renamed aside. Any other root that opens gets no confirm and no write. When
// confirm returns false, or ctx ends before the first write, every file keeps its bytes
// and its name.
//
// A root that holds a part or a segment file and no head or log of its database gets
// a new database: Repair lists each segment file and each part file, and once confirm
// returns true, it renames each one aside, then writes head 1 with a new identity,
// which the store of WithIdentityStore gets first, as an Open that makes a database
// does.
//
// Repair keeps whole files only: it sets aside each file that ends with no sample in
// the database. The next open, a delete, or a compaction can remove the other bytes
// that Report.Unplaced and Report.Tails list. To keep them, copy the file that
// RepairExtent.Filename names before confirm returns true.
//
// Repair refuses a root of the old layout, which Open converts, with an error that
// wraps errors.ErrUnsupported. It returns the error of recovery for damage that it does
// not repair, such as a root with logs where no head and no log header passes. It
// returns a zero Report with each error. An error after the commit point is a
// CommittedError, which holds the report of the committed repair.
func Repair(
	ctx context.Context,
	dirname string,
	confirm func(Report) bool,
	opts ...Option,
) (Report, error) {
	o, err := newOptions(dirname, opts...)
	if err != nil {
		return Report{}, err
	}
	if err = openFS(o); err != nil {
		return Report{}, err
	}
	return recovery.RepairRoot(ctx, &o.RootConfig, confirm)
}

// Report is what a repair of the pointer log layout found in a root, and what it did.
type Report = recovery.Report

// BadFrame is a bad frame of a log, which a valid frame or a later log follows.
type BadFrame = recovery.BadFrame

// BadPart is a part of the checkpoint that a repair cannot read.
type BadPart = recovery.BadPart

// Unread is a channel of a bad part with live records that a repair does not read.
type Unread = recovery.Unread

// BadFile is a head, a log, or a part file that a repair does not load, or a log that
// is missing, with each missing log right after it.
type BadFile = recovery.BadFile

// CommittedError is the error of a repair that failed after its commit point.
type CommittedError = recovery.CommittedError

// Revived is what a repair loads of a key from the parts older than its oldest log.
type Revived = recovery.Revived

// RepairExtent is an extent of samples of a segment that a repair lists.
type RepairExtent = recovery.RepairExtent

// RepairFile is a segment file that a repair lists, or a version 0 segment in an old
// data file, which other segments share.
type RepairFile = recovery.RepairFile

// RepairSegment is a segment that a repair lists.
type RepairSegment = recovery.RepairSegment

// RepairRecord is a record of a log that a repair lists.
type RepairRecord = recovery.RepairRecord

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault

import (
	"context"
	"fmt"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

const (
	diskFullKey = "storage_fault/disk_full"
	diskLowKey  = "storage_fault/disk_low"
	// unsavedKey starts the key of each stretch of time that a full disk left unsaved.
	unsavedKey = "storage_fault/unsaved"
)

const diskFullDescription = "The disk is full. Live values and control still work. " +
	"Delete data to start saving again."

func diskLowDescription(err error) string {
	left := "less than a day"
	if low, _ := errors.AsType[storage.DiskLowError](err); low.Days == 1 {
		left = "about 1 day"
	} else if low.Days > 1 {
		left = fmt.Sprintf("about %d days", low.Days)
	}
	return fmt.Sprintf(
		"The disk fills in %s at the current rate. Delete data or add space.",
		left,
	)
}

// unsavedStatus returns the status of a full disk that left tr unsaved.
func unsavedStatus(tr telem.TimeRange) status.Status[any] {
	clock := "3:04 PM"
	if tr.Span() < telem.Minute {
		clock = "3:04:05 PM"
	}
	date := "Jan 2, " + clock
	start, end := tr.Start.Time().Local(), tr.End.Time().Local()
	layout := clock
	if start.YearDay() != end.YearDay() || start.Year() != end.Year() {
		layout = date
	}
	return status.Status[any]{
		Key:     unsavedKey + "/" + strconv.FormatInt(int64(tr.Start), 10),
		Variant: status.VariantInfo,
		Message: fmt.Sprintf(
			"Data from %s to %s was not saved",
			start.Format(layout),
			end.Format(layout+" MST"),
		),
		Description: fmt.Sprintf(
			"The disk was full from %s to %s. The Core saves data again. Delete this "+
				"status once you have read it.",
			start.Format(date),
			end.Format(date+" MST"),
		),
		Time: tr.End,
	}
}

// trackDiskFull keeps the start of a full disk as the time of its status, which lasts
// through a restart of the Core. pending holds the statuses that the pass raises. It
// returns true when pending holds a full disk whose status is stored already, since
// storage reports a full disk again and again. When ended is true and the disk was
// full, it raises the status of the time that was not saved.
func trackDiskFull(
	ctx context.Context,
	tx gorp.Tx,
	w status.Writer,
	pending map[string]status.Status[any],
	ended bool,
) (shown bool, err error) {
	now, full := pending[diskFullKey]
	if !full && !ended {
		return false, nil
	}
	var was status.Status[any]
	if err = gorp.BindValue(gorp.NewRetrieve[status.Key, *status.Status[any]](), &was).
		Where(gorp.MatchKeys[status.Key, *status.Status[any]](diskFullKey)).
		Exec(ctx, tx); err != nil {
		return false, errors.Skip(err, query.ErrNotFound)
	}
	if full {
		return was.Time <= now.Time, nil
	}
	gap := unsavedStatus(was.Time.Range(telem.Now()))
	return false, w.Set(ctx, &gap)
}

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
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// maxListed is the number of entries of each list in the status of a repair. The log of
// the Core holds every entry.
const maxListed = 20

// repairedKeyOf returns the status key of the repair of rep. It ends in the generation
// of the log that the repair wrote, so a later repair keeps the list of this one.
func repairedKeyOf(rep cesium.Report) string {
	return fmt.Sprintf("%s/%d", repairedKey, rep.Generation)
}

// repairedDescription says what the repair of rep rebuilt, and what it left out of the
// database.
func repairedDescription(rep cesium.Report) string {
	var samples int64
	for _, r := range rep.Rebuilt {
		samples += r.Samples
	}
	parts := []string{fmt.Sprintf(
		"At a start, the Core found damage in its telemetry files and repaired it. It "+
			"rebuilt %d samples from the telemetry files.",
		samples,
	)}
	if missing := missingOf(rep); len(missing) > 0 {
		parts = append(
			parts,
			fmt.Sprintf("The database does not hold: %s.", listed(missing, "; ")),
		)
	} else {
		parts = append(parts, "It found no data that it could not place.")
	}
	if len(rep.Removed)+len(rep.Unrecovered) > 0 {
		parts = append(
			parts,
			"A start removes a `.seg` file that is put back, so keep "+
				"a copy of each file that you need in another directory.",
		)
	}
	if revived := revivedOf(rep); len(revived) > 0 {
		parts = append(parts, fmt.Sprintf(
			"The damage held deletes, so samples that a user deleted can be back in "+
				"channels %s.",
			listed(revived, ", "),
		))
	}
	parts = append(parts, "Delete this status once you no longer need it.")
	return strings.Join(parts, " ")
}

// missingOf names the data that the repair of rep left out of the database: the
// segments whose files are gone, the data that lost its stamps with them, the extents
// that it did not place, and the files that it set aside.
func missingOf(rep cesium.Report) []string {
	out := make(
		[]string,
		0,
		len(rep.Removed)+len(rep.Untimed)+len(rep.Unplaced)+len(rep.Unrecovered),
	)
	for _, s := range rep.Removed {
		out = append(out, fmt.Sprintf(
			"segment %d of channel %d, whose file is gone",
			s.Segment,
			s.Key,
		))
	}
	for _, r := range rep.Untimed {
		out = append(out, fmt.Sprintf(
			"%d samples in segment %d of channel %d, %s (no stamps)",
			r.Samples,
			r.Segment,
			r.Key,
			timeRange(r.TimeRange),
		))
	}
	for _, r := range rep.Unplaced {
		out = append(out, fmt.Sprintf(
			"%d samples in segment %d of channel %d, %s (%s)",
			r.Samples,
			r.Segment,
			r.Key,
			timeRange(r.TimeRange),
			r.Reason,
		))
	}
	for _, f := range rep.Unrecovered {
		out = append(out, fmt.Sprintf("the file `%s` (%s)", f.Name, f.Reason))
	}
	return out
}

// revivedOf returns the channels whose deletes of samples the repair of rep lost: those
// of the bad frames, and those of a lost head, whose segments it loads from older
// parts.
func revivedOf(rep cesium.Report) []string {
	var keys []cesium.ChannelKey
	add := func(key cesium.ChannelKey) {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	for _, r := range rep.Lost {
		if r.Kind == "Tombstone" {
			add(r.Key)
		}
	}
	for _, r := range rep.Revived {
		add(r.Key)
	}
	slices.Sort(keys)
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = strconv.FormatUint(uint64(key), 10)
	}
	return out
}

func timeRange(tr telem.TimeRange) string {
	if tr.IsZero() {
		return "time range unknown"
	}
	return fmt.Sprintf("from %s to %s", tr.Start, tr.End)
}

// listed joins the first maxListed of entries with sep, and says how many more the log
// of the Core holds.
func listed(entries []string, sep string) string {
	if len(entries) <= maxListed {
		return strings.Join(entries, sep)
	}
	return fmt.Sprintf(
		"%s%sand %d more, which the log of the Core lists",
		strings.Join(entries[:maxListed], sep),
		sep,
		len(entries)-maxListed,
	)
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	group "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
)

// HandleMigration turns the name of each stored channel into its handle, which the
// channel keeps in its name until version 3. A name that handle.Fits accepts stays as
// it is, a keyword too, since the programs and scripts of the store use it. It renames
// each other channel, and each one whose name an earlier channel in the same group
// holds in any case, and stages each rename (StageRename). Built-ins come first and
// keep their names, then the rest from the highest key down, so the channel with the
// highest key keeps a repeated name: a v0.62 Core read any one of them, in no fixed
// order, and the text passes read that one. A repeated name keeps its case and gets the
// first suffix (_2, _3) that no other channel holds. Any other new name is what
// handle.From makes of the old one, or "channel_<key>" when that is empty, with such a
// suffix when a channel holds it. It runs after the step that names each unnamed
// channel.
var HandleMigration = migrate.New("v63_channel_handles", migrateHandles)

// sibling is a handle, in the form of handle.Fold, in a group, or in no group when
// group is zero.
type sibling struct {
	group  group.Key
	handle handle.Handle
}

func migrateHandles(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
	var channels []Channel
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return err
	}
	slices.SortFunc(channels, claimOrder)
	moves, taken := markMoves(channels)
	var changed []Channel
	for i, c := range channels {
		if !moves[i] {
			continue
		}
		reason, base := ReasonRepeat, c.Name
		if !handle.Fits(c.Name) {
			reason, base = ReasonFormat, channelHandle(c)
		}
		if err := StageRename(ctx, tx, c.ResourceID(), c.Name, reason); err != nil {
			return err
		}
		c.Name = freeHandle(base, taken.Contains)
		taken.Add(handle.Fold(c.Name))
		changed = append(changed, c)
	}
	return gorp.WrapWriter[Key, *Channel](tx).Set(ctx, lo.ToSlicePtr(changed)...)
}

// channelHandle returns the handle that the name of c gives.
func channelHandle(c Channel) handle.Handle {
	return handle.From(c.Name, "channel_"+c.Key().String())
}

// freeHandle returns base when taken reports false for it, and else base with the first
// suffix (_2, _3) for which taken reports false. It calls taken with the handle in the
// form of handle.Fold.
func freeHandle(
	base handle.Handle,
	taken func(handle.Handle) bool,
) handle.Handle {
	free := base
	for n := 2; taken(handle.Fold(free)); n++ {
		free = handle.Numbered(base, n)
	}
	return free
}

// claimOrder puts internal channels first, then the highest key, so each channel claims
// its name before the channels after it.
func claimOrder(a, b Channel) int {
	if a.Internal != b.Internal {
		if a.Internal {
			return -1
		}
		return 1
	}
	return cmp.Compare(b.Key(), a.Key())
}

// markMoves reports which of channels, in claim order, take a new name, and returns the
// names that the others keep, in the form of handle.Fold.
func markMoves(channels []Channel) ([]bool, set.Set[handle.Handle]) {
	var (
		claimed = make(set.Set[sibling], len(channels))
		moves   = make([]bool, len(channels))
		taken   = make(set.Set[handle.Handle], len(channels))
	)
	for i, c := range channels {
		if !c.Internal && !handle.Fits(c.Name) {
			moves[i] = true
			continue
		}
		at := placeOf(c)
		moves[i] = !c.Internal && claimed.Contains(at)
		claimed.Add(at)
		if !moves[i] {
			taken.Add(at.handle)
		}
	}
	return moves, taken
}

func placeOf(c Channel) sibling {
	return sibling{group: lo.FromPtr(c.Group), handle: handle.Fold(c.Name)}
}

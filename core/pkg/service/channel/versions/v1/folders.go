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
	"context"
	"fmt"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	group "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
)

// MetricsHandle is the handle of the top-level channel folder in which the Core stores
// its metrics channels. The metrics service keeps its own copy of the name that gives
// it.
const MetricsHandle handle.Handle = "metrics"

// NewFolderHandleMigration returns the migration that gives each stored channel folder
// the handle that its name gives, with the first suffix (_2, _3) that no channel and no
// earlier folder beside it holds. Folders choose by key, which is a random order for v4
// UUIDs. Two exceptions keep MetricsHandle at the top level for the metrics folder: of
// several folders whose names give it, the one that holds the metrics index channel of
// host chooses first, and a top-level channel that holds it takes a suffix, which is a
// staged rename (StageRename). It runs after HandleMigration.
func NewFolderHandleMigration(host node.Key) gorp.Migration {
	// The metrics index channel that a v0.62 Core made in its metrics folder.
	index := fmt.Sprintf("sy_node_%s_metrics_time", host)
	return migrate.New(
		"v63_channel_folder_handles",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return migrateFolderHandles(ctx, tx, index)
		},
	)
}

func migrateFolderHandles(ctx context.Context, tx gorp.Tx, index string) error {
	var channels []Channel
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return err
	}
	// The group table opens first and migrates its folders, so they have a handle
	// field.
	var folders []group.Group
	if err := gorp.BindValues(gorp.NewRetrieve[group.Key, *group.Group]().
		Where(gorp.Match(func(_ gorp.Context, g *group.Group) (bool, error) {
			return g.Scope == resource.TypeChannel, nil
		})), &folders).
		Exec(ctx, tx); err != nil {
		return err
	}
	slices.SortFunc(folders, func(a, b group.Group) int { return a.Key.Compare(b.Key) })
	taken := make(set.Set[sibling], len(channels)+len(folders))
	for _, c := range channels {
		taken.Add(placeOf(c))
	}
	if err := vacateMetrics(ctx, tx, channels, taken); err != nil {
		return err
	}
	if i := metricsFolder(folders, channels, index); i >= 0 {
		folders[i].Handle = MetricsHandle
		taken.Add(sibling{handle: MetricsHandle})
	}
	for i := range folders {
		f := &folders[i]
		if f.Handle != "" {
			continue
		}
		parent, err := parentKey(*f)
		if err != nil {
			return err
		}
		base := folderHandle(*f)
		f.Handle = base
		for n := 2; taken.Contains(sibling{group: parent, handle: f.Handle}); n++ {
			f.Handle = handle.Numbered(base, n)
		}
		taken.Add(sibling{group: parent, handle: f.Handle})
	}
	return gorp.WrapWriter[group.Key, *group.Group](tx).
		Set(ctx, lo.ToSlicePtr(folders)...)
}

// vacateMetrics gives the top-level channel that holds MetricsHandle a free handle, and
// stages the rename. The metrics service makes the folder later when the store holds
// none. taken holds the place of each channel, and gets the new one.
func vacateMetrics(
	ctx context.Context,
	tx gorp.Tx,
	channels []Channel,
	taken set.Set[sibling],
) error {
	metrics := sibling{handle: MetricsHandle}
	at := slices.IndexFunc(
		channels, func(c Channel) bool { return placeOf(c) == metrics },
	)
	if at < 0 {
		return nil
	}
	c := channels[at]
	if err := StageRename(
		ctx, tx, c.ResourceID(), c.Name, ReasonMetricsFolder,
	); err != nil {
		return err
	}
	handles := make(set.Set[handle.Handle], len(channels))
	for _, other := range channels {
		handles.Add(handle.Fold(other.Name))
	}
	c.Name = freeHandle(c.Name, handles.Contains)
	taken.Remove(metrics)
	taken.Add(placeOf(c))
	return gorp.WrapWriter[Key, *Channel](tx).Set(ctx, &c)
}

// metricsFolder returns the index of the top-level folder that gets MetricsHandle: of
// those whose name gives it, the one that holds the channel named index, or else the
// first. It returns -1 when no name gives it.
func metricsFolder(folders []group.Group, channels []Channel, index string) int {
	var holder group.Key
	for _, c := range channels {
		if c.Name == index && c.Group != nil {
			holder = *c.Group
		}
	}
	kept := -1
	for i, f := range folders {
		if f.Parent == nil && folderHandle(f) == MetricsHandle &&
			(kept < 0 || f.Key == holder) {
			kept = i
		}
	}
	return kept
}

// folderHandle returns the handle that the name of f gives.
func folderHandle(f group.Group) handle.Handle {
	return handle.From(f.Name, handle.Handle(resource.TypeGroup))
}

// parentKey returns the key of the folder that holds f, or the zero key when f is
// top-level.
func parentKey(f group.Group) (group.Key, error) {
	if f.Parent == nil {
		return group.Key{}, nil
	}
	if f.Parent.Type != resource.TypeGroup {
		return group.Key{}, errors.Newf(
			"channel folder %s sits in %s",
			f.Key,
			*f.Parent,
		)
	}
	return uuid.Parse(f.Parent.Key)
}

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
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	groupv2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/set"
)

// FolderNameRuleMigration renames each stored channel folder whose name a path cannot
// hold, whose name starts or ends with whitespace, or whose name in NFC an earlier
// folder in the same parent holds, and stages each rename (StageRename). Names in NFC
// come first, then the rest, each by key, which is a random order for v4 UUIDs. A new
// name is the old one with each '.' as '_' and each invalid byte as U+FFFD, in NFC,
// with no whitespace at its ends, or "folder" when that is empty, with the first suffix
// (_2, _3) that no other folder in the same parent holds. It writes each name that it
// keeps in NFC, with no staged rename. It leaves each top-level MetricsFolder to the
// clash pass, which knows the one that the Core uses, and each folder of another scope
// as it is. It runs after the step of the group table that sets each parent.
var FolderNameRuleMigration = migrate.New("v63_folder_name_rule", migrateFolderNameRule)

// folderSibling is a name in a parent, or at the top when parent is zero.
type folderSibling struct {
	parent resource.ID
	name   string
}

func migrateFolderNameRule(
	ctx context.Context,
	tx gorp.Tx,
	_ alamos.Instrumentation,
) error {
	var groups []groupv2.Group
	if err := gorp.BindValues(gorp.NewRetrieve[groupv2.Key, *groupv2.Group]().
		Where(gorp.Match(func(_ gorp.Context, g *groupv2.Group) (bool, error) {
			return g.Scope == resource.TypeChannel, nil
		})), &groups).
		Exec(ctx, tx); err != nil {
		return err
	}
	slices.SortFunc(groups, claimFolderOrder)
	moves, taken := markFolderMoves(groups)
	var changed []groupv2.Group
	for i, g := range groups {
		if !moves[i] {
			if nfc := normalizeName(g.Name); nfc != g.Name {
				g.Name = nfc
				changed = append(changed, g)
			}
			continue
		}
		parent := folderParent(g)
		base := sanitizeName(g.Name)
		if base == "" {
			base = "folder"
		}
		name := FreeName(base, func(name string) bool {
			return taken.Contains(folderSibling{parent: parent, name: name})
		})
		taken.Add(folderSibling{parent: parent, name: name})
		if err := StageRename(
			ctx,
			tx,
			g.ResourceID(),
			g.Name,
			renameReason(g.Name),
		); err != nil {
			return err
		}
		g.Name = name
		changed = append(changed, g)
	}
	return gorp.WrapWriter[groupv2.Key, *groupv2.Group](
		tx,
	).Set(ctx, lo.ToSlicePtr(changed)...)
}

// claimFolderOrder puts names in NFC first, then each by key, so each folder claims its
// name before the folders after it.
func claimFolderOrder(a, b groupv2.Group) int {
	// On a tie in NFC, the name that is in NFC keeps it.
	if aNFC, bNFC := inNFC(a.Name), inNFC(b.Name); aNFC != bNFC {
		if aNFC {
			return -1
		}
		return 1
	}
	return a.Key.Compare(b.Key)
}

// markFolderMoves reports which of groups, in claim order, take a new name, and returns
// the names that the others keep in each parent.
func markFolderMoves(groups []groupv2.Group) ([]bool, set.Set[folderSibling]) {
	var (
		claimed = make(set.Set[folderSibling], len(groups))
		moves   = make([]bool, len(groups))
		taken   = make(set.Set[folderSibling], len(groups))
		metrics = folderSibling{name: MetricsFolder}
	)
	for i, g := range groups {
		if needsRename(g.Name) {
			moves[i] = true
			continue
		}
		at := folderSibling{
			parent: folderParent(g),
			name:   normalizeName(g.Name),
		}
		if at == metrics {
			taken.Add(at)
			continue
		}
		moves[i] = claimed.Contains(at)
		claimed.Add(at)
		if !moves[i] {
			taken.Add(at)
		}
	}
	return moves, taken
}

func folderParent(g groupv2.Group) resource.ID {
	if g.Parent == nil {
		return resource.ID{}
	}
	return *g.Parent
}

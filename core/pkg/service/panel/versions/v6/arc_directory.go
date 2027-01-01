// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
)

// ArcDirectoryTabsMigration gives each Arc folder that a tab of a stored panel shows
// its new resource type.
var ArcDirectoryTabsMigration = migrate.NewEntry(
	"v63_rename_arc_directory_tabs",
	func(_ context.Context, p Panel) (Panel, error) {
		renameArcDirectories(&p.Root)
		return p, nil
	},
)

func renameArcDirectories(n *Node) {
	switch v := n.Variant.(type) {
	case SplitNode:
		renameArcDirectories(&v.First)
		renameArcDirectories(&v.Last)
		n.Variant = v
	case LeafNode:
		for i, t := range v.Tabs {
			if r, ok := t.Variant.(ResourceTab); ok {
				r.Resource, _ = resource.RenameArcDirectory(r.Resource)
				v.Tabs[i].Variant = r
			}
		}
	}
}

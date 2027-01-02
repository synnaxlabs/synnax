// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type resource } from "@synnaxlabs/client";
import { Arc } from "@synnaxlabs/pluto";

import { Tree } from "@/platform/tree";

// The node that holds a folder or an Arc. An Arc with no folder sits in the root.
const parentOf = (key: arc.folder.Key | undefined, root: resource.ID): resource.ID =>
  key == null ? root : arc.folder.resourceID(key);

const useMatches: Tree.UseMatches = (query) => {
  const params = query == null ? null : { searchTerm: query.term, limit: query.limit };
  // The root holds the tree, so it is never a match.
  const folders = Arc.Folder.useResultList(
    params == null ? null : { ...params, nested: true },
  );
  const arcs = Arc.useResultList(params);
  if (query == null) return [{ variant: "loading" }];
  const { root } = query;
  return [
    Tree.toMatches(folders, (d) => ({
      ...Tree.toResource("arc_folder")(d),
      parent: parentOf(d.parent, root),
    })),
    Tree.toMatches(arcs, (a) => ({
      ...Tree.toResource("arc")(a),
      parent: parentOf(a.folder, root),
    })),
  ];
};

const usePlacement = Tree.createUsePlacement({
  type: "arc_folder",
  parentOf: (d: arc.folder.Folder) =>
    d.parent == null ? null : arc.folder.resourceID(d.parent),
  useAncestors: Arc.Folder.useResultAncestors,
});

/** Searches the Arcs and folders of the tree under the root folder. */
export const useSearch = Tree.createSearch({ noun: "Arcs", useMatches, usePlacement });

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/arc/editor/path/Path.css";

import type { arc } from "@synnaxlabs/client";
import { Breadcrumb } from "@synnaxlabs/lyra/breadcrumb";
import { Arc } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Arc as PlatformArc } from "@/platform/arc";
import { CSS } from "@/platform/css";

// pathOf returns the folders from below the root down to the folder with the key, root
// side first.
const pathOf = (
  folders: arc.folder.Folder[],
  key: arc.folder.Key,
): arc.folder.Folder[] => {
  const byKey = new Map(folders.map((d) => [d.key, d]));
  const path: arc.folder.Folder[] = [];
  let d = byKey.get(key);
  while (d?.parent != null) {
    path.unshift(d);
    d = byKey.get(d.parent);
  }
  return path;
};

/** The folders that hold the Arc, then the Arc, as a read-only breadcrumb. */
export const Path = (): ReactElement => {
  const name = Arc.useName();
  const TypeIcon = PlatformArc.TYPE_ICONS[Arc.useType()];
  const folder = Arc.useFolder();
  const ancestors = Arc.Folder.useResultAncestors(
    folder == null ? null : { keys: [folder] },
  );
  const folders =
    folder != null && ancestors.variant === "success"
      ? pathOf(ancestors.data, folder)
      : [];
  return (
    <Breadcrumb.Breadcrumb className={CSS.BE("arc-editor", "path")} level="small">
      {folders.map(({ key, name }) => (
        <Breadcrumb.Segment key={key} color={8}>
          {name}
        </Breadcrumb.Segment>
      ))}
      <Breadcrumb.Segment color={8} gap="small">
        <TypeIcon />
        {name}
      </Breadcrumb.Segment>
    </Breadcrumb.Breadcrumb>
  );
};

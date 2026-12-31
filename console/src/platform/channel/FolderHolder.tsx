// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/FolderHolder.css";

import type { group, project } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Project, Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useSyncExternalStore } from "react";

import { CSS } from "@/platform/css";

export const GLOBAL = "global";

/** @returns the project that holds the folder, "global", or null while it loads. */
export const useFolderHolder = (
  folder: group.Group,
): project.Key | typeof GLOBAL | null => {
  const client = Synnax.use();
  const subscribe = (onChange: () => void) =>
    client?.groups.onAncestorsChange(folder.key, onChange) ?? (() => {});
  return useSyncExternalStore(subscribe, () => {
    const ancestors = client?.groups.getCachedAncestors(folder.key);
    if (ancestors == null) return null;
    const { parent } = ancestors.at(-1) ?? folder;
    return parent?.type === "project" ? parent.key : GLOBAL;
  });
};

export interface FolderHolderProps {
  folder: group.Group;
  /** The project of what the folder takes. Without it, that is global. */
  home?: project.Key;
}

/** Names the project of a folder, or "Global", when it is not the home. */
export const FolderHolder = ({
  folder,
  home,
}: FolderHolderProps): ReactElement | null => {
  const holder = useFolderHolder(folder);
  const stays = holder == null || holder === (home ?? GLOBAL);
  const { data } = Project.useResult(
    stays || holder === GLOBAL ? null : { key: holder },
  );
  const name = holder === GLOBAL ? "Global" : data?.name;
  if (stays || name == null) return null;
  return (
    <Text.Text level="small" color={9} className={CSS.BE("folder", "holder")}>
      {name}
    </Text.Text>
  );
};

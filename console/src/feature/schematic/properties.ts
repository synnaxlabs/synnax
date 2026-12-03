// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, schematic } from "@synnaxlabs/client";
import { Schematic, Synnax } from "@synnaxlabs/pluto";

import { removeShielded } from "@/feature/schematic/arrange";
import { Category } from "@/feature/schematic/category";
import { Session } from "@/session";

type Config = Schematic.ElementConfig;

/**
 * @returns the elements of the selection that a paste changes: all but group boxes and
 * the members of locked groups.
 */
export const targetsOf = (
  configs: Map<string, Config>,
  parentOf: Map<string, string>,
  locked: ReadonlySet<string>,
): Map<string, Config> =>
  new Map(
    [...removeShielded(configs, parentOf, locked)].filter(
      ([, c]) => c.variant !== Schematic.Node.GroupBox.VARIANT,
    ),
  );

/** @returns the config that a copy takes: that of the one target, or null. */
export const sourceOf = (targets: Map<string, Config>): Config | null =>
  targets.size === 1 ? [...targets.values()][0] : null;

/** @returns the categories that a paste of the copied config changes on a target. */
export const pastableOf = (
  copied: Config,
  targets: Map<string, Config>,
): Category.Key[] =>
  Category.KEYS.filter((c) =>
    [...targets.values()].some((t) => Category.applies(copied, t, c)),
  );

/** Copies the properties of one element and pastes them onto others. */
export interface Clipboard {
  /** Copies the properties of the one target in the keys. */
  copy: (keys: string[]) => void;
  /** Pastes the copied properties in the categories onto the targets, as one edit. */
  paste: (keys: string[], categories: Category.Key[]) => void;
}

/**
 * @returns the property clipboard of the schematic in scope. It reads the schematic
 * when it runs, so its caller does not re-render when the schematic changes.
 */
export const useClipboard = (): Clipboard => {
  const client = Synnax.use();
  const key = Schematic.useKey();
  const dispatch = Schematic.useSingleDispatch();
  const sessionDispatch = Session.useDispatch();
  const getCopied = Session.Schematic.useGetCopied();
  const targetsFor = (keys: string[]): Map<string, Config> | null => {
    if (client == null) return null;
    const doc = client.schematics.watch(key).getCached();
    if (!query.isLive(doc)) return null;
    const all = client.schematics.configsOf(doc);
    const configs = new Map<string, Config>();
    keys.forEach((k) => {
      const cfg = all[k];
      if (cfg != null) configs.set(k, cfg);
    });
    return targetsOf(
      configs,
      Schematic.Group.buildParentOf(doc.nodes),
      Schematic.Group.lockedOf(doc.nodes),
    );
  };
  return {
    copy: (keys) => {
      const targets = targetsFor(keys);
      const config = targets == null ? null : sourceOf(targets);
      if (config != null) sessionDispatch(Session.Schematic.copyProperties({ config }));
    },
    paste: (keys, categories) => {
      const copied = getCopied();
      const targets = targetsFor(keys);
      if (copied == null || targets == null) return;
      const actions = [...targets].flatMap(([k, base]) =>
        schematic.setChanged({
          key: k,
          base,
          next: Category.paste(copied, base, categories),
        }),
      );
      if (actions.length > 0) dispatch(actions);
    },
  };
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Schematic, Synnax, Text } from "@synnaxlabs/pluto";

import { Category } from "@/feature/schematic/category";
import { Session } from "@/session";

type Config = Schematic.ElementConfig;

/**
 * @returns the elements of the selection that a paste changes: all but group boxes. A
 * lock does not stop a paste.
 */
export const targetsOf = (configs: Map<string, Config>): Map<string, Config> =>
  new Map([...configs].filter(([, c]) => !Schematic.Node.GroupBox.isConfig(c)));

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
 * @returns the property clipboard of the schematic in scope. It reads the target
 * configs at paste time and leaves the scale of a fitted coil to its tank.
 */
export const useClipboard = (): Clipboard => {
  const client = Synnax.use();
  const read = Schematic.useRead();
  const edit = Schematic.useEdit();
  const sessionDispatch = Session.useDispatch();
  const getCopied = Session.Schematic.useGetCopied();
  const handleError = Status.useErrorHandler();
  const fitted = Schematic.Node.Coil.useFitted();
  const targetsIn = (s: schematic.Schematic, keys: string[]): Map<string, Config> => {
    const selected = new Set(keys);
    const elements = [...s.nodes, ...s.edges].filter(({ key }) => selected.has(key));
    return targetsOf(new Map(elements.map(({ key, config }) => [key, config])));
  };
  return {
    copy: (keys) => {
      const s = read();
      const config = s == null ? null : sourceOf(targetsIn(s, keys));
      if (client == null || config == null) return;
      const looks = Text.looksIn(client, config);
      sessionDispatch(Session.Schematic.copyProperties({ config, looks }));
    },
    paste: (keys, categories) =>
      handleError(async () => {
        const copied = getCopied();
        if (client == null || copied == null) return;
        const { config, looks } = copied;
        const project = read()?.project;
        const pasteRef = await Text.createPasteRef(client, config, project, looks);
        const source = query.mapNamed(config, (ref) => pasteRef(ref) ?? ref);
        const lookup: Category.Lookup = {
          dataTypeOf: (key) => {
            const ch = client.channels.watch(key).getCached();
            return query.isLive(ch) ? ch.dataType : undefined;
          },
          specOf: (key) => {
            const symbol = client.schematics.symbols.watch(key).getCached();
            return query.isLive(symbol) ? symbol.data : undefined;
          },
        };
        edit((s) =>
          [...targetsIn(s, keys)].flatMap(([key, base]) =>
            schematic.setChanged({
              key,
              base,
              next: Category.paste(source, base, categories, fitted.has(key), lookup),
            }),
          ),
        );
      }, "Failed to paste properties"),
  };
};

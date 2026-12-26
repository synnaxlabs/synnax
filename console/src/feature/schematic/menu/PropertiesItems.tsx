// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import { PROPERTIES_COMMANDS } from "@/feature/schematic/commands";
import {
  pastableOf,
  sourceOf,
  targetsOf,
  useClipboard,
} from "@/feature/schematic/properties";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/**
 * Copy properties for one element, and Paste properties for the categories that change
 * an element in the selection. Shows in edit mode only.
 */
export const PropertiesItems = (): ReactElement | null => {
  const { editable, target, keys } = Schematic.Menu.useContext();
  const selected = editable && target !== "canvas" ? keys : [];
  const configs = Schematic.useConfigs({ keys: selected });
  const copied = Session.Schematic.useSelectCopied();
  const { copy, paste } = useClipboard();
  const targets = targetsOf(configs);
  const copyable = sourceOf(targets) != null;
  const pastable = copied == null ? [] : pastableOf(copied, targets);
  if (!copyable && pastable.length === 0) return null;
  return (
    <Vis.PropertiesItems
      commands={PROPERTIES_COMMANDS}
      copyable={copyable}
      categories={pastable}
      names={Category.NAMES}
      onCopy={() => copy(keys)}
      onPaste={(c) => paste(keys, c == null ? Category.KEYS : [c])}
    />
  );
};

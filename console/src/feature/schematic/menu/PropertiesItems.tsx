// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import {
  pastableOf,
  sourceOf,
  targetsOf,
  useClipboard,
} from "@/feature/schematic/properties";
import { PROPERTIES_TRIGGERS } from "@/feature/schematic/triggers";
import { Session } from "@/session";

/**
 * Copy properties for one element, and Paste properties for the categories that change
 * an element in the selection. Shows in edit mode only.
 */
export const PropertiesItems = (): ReactElement | null => {
  const { editable, target, keys } = Schematic.Menu.useContext();
  const selected = editable && target !== "canvas" ? keys : [];
  const configs = Schematic.useConfigs({ keys: selected });
  const parentOf = Schematic.useParentOf();
  const locked = Schematic.useLocked();
  const copied = Session.Schematic.useSelectCopied();
  const { copy, paste } = useClipboard();
  const targets = targetsOf(configs, parentOf, locked);
  const copyable = sourceOf(targets) != null;
  const pastable = copied == null ? [] : pastableOf(copied, targets);
  if (!copyable && pastable.length === 0) return null;
  return (
    <>
      {copyable && (
        <Menu.Item
          itemKey="copy-properties"
          onClick={() => copy(keys)}
          triggerIndicator={PROPERTIES_TRIGGERS.copy}
        >
          <Icon.Copy />
          Copy properties
        </Menu.Item>
      )}
      {pastable.length > 0 && (
        <Menu.Sub itemKey="paste-properties" textValue="Paste properties">
          <Menu.SubTrigger>
            <Icon.Paste />
            Paste properties
          </Menu.SubTrigger>
          <Menu.Dialog aria-label="Paste properties">
            <Menu.Menu gap="small">
              <Menu.Item
                itemKey="all"
                onClick={() => paste(keys, Category.KEYS)}
                triggerIndicator={PROPERTIES_TRIGGERS.paste}
              >
                All
              </Menu.Item>
              <Menu.Divider />
              {pastable.map((c) => (
                <Menu.Item key={c} itemKey={c} onClick={() => paste(keys, [c])}>
                  {Category.NAMES[c]}
                </Menu.Item>
              ))}
            </Menu.Menu>
          </Menu.Dialog>
        </Menu.Sub>
      )}
    </>
  );
};

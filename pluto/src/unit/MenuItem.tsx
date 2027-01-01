// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/unit/Select.css";

import type { channel, enumeration } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { unique, unit } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Items } from "@/unit/Items";
import { options } from "@/unit/options";
import { change, type Settings } from "@/unit/settings";

/** A config that shows the numbers of a channel, or takes commands for one. */
export interface Target extends Settings {
  units: string;
  channel?: channel.Key;
  commandChannel?: channel.Key;
  enumeration?: enumeration.Key;
}

/** Props for {@link MenuItem}. */
export interface MenuItemProps<K extends string, T extends Target> {
  /** The configs that the menu acts on, by the key of their item. */
  targets: Map<K, T>;
  /** Called with each target in another unit, its numbers at the same quantity. */
  onChange: (targets: Map<K, T>) => void;
}

// A pick ends the task, so it closes the whole menu.
const CLOSES = { propagateClick: true, [Menu.CLOSES_ATTRIBUTE]: true };

const channelOf = ({ channel, commandChannel }: Target): channel.Key =>
  channel ?? commandChannel ?? 0;

const sharedOf = (units: string[]): string | undefined => {
  const [first, ...rest] = unique.unique(units);
  return rest.length === 0 ? first : undefined;
};

/**
 * The menu item that shows the numbers of the targets in another unit. It acts on the
 * targets whose channel has a unit and that take no names from an enumeration, and
 * renders nothing when they measure different things or none has a unit.
 */
export const MenuItem = <K extends string, T extends Target>({
  targets,
  onChange,
}: MenuItemProps<K, T>): ReactElement | null => {
  const keys = unique
    .unique([...targets.values()].map(channelOf))
    .filter((k) => k !== 0);
  const { data: channels = [] } = Channel.useResultMultiple(
    keys.length === 0 ? null : { where: { key: { in: keys } } },
  );
  const recorded = new Map(
    channels
      .filter((c) => unit.measures(c.dataType) && unit.find(c.unit) != null)
      .map((c) => [c.key, c.unit]),
  );
  const shown = [...targets].flatMap(([key, target]) => {
    const from = recorded.get(channelOf(target));
    // Another unit does not convert the entries, so each would mean another quantity.
    return from == null || target.enumeration != null ? [] : [{ key, target, from }];
  });
  const sources = unique.unique(shown.map(({ from }) => from));
  const [first] = sources;
  if (first == null) return null;
  const listed = new Set(options([first]).map((u) => u.symbol));
  if (!sources.every((s) => listed.has(unit.normalize(s)))) return null;
  return (
    <Menu.Sub itemKey="units" textValue="Units">
      <Menu.SubTrigger>
        <Icon.Scale />
        Units
      </Menu.SubTrigger>
      <Select.Frame<string, undefined>
        value={sharedOf(shown.map(({ target }) => unit.normalize(target.units)))}
        onChange={(next: string) =>
          onChange(
            new Map(
              shown.map(({ key, target, from }) => [key, change(target, from, next)]),
            ),
          )
        }
        closeDialogOnSelect
      >
        <Select.Dialog
          surface="menu"
          aria-label="Units"
          className={CSS.BE("unit-select", "dialog")}
        >
          <Select.SimpleBody
            resourceName="unit"
            footer={
              <Select.Item itemKey="" textValue="Auto" {...CLOSES}>
                <Icon.Auto />
                {sharedOf(sources) ?? "Unit of each channel"}
                <Input.AutoBadge />
              </Select.Item>
            }
          >
            <Items sources={[first]} {...CLOSES} />
          </Select.SimpleBody>
        </Select.Dialog>
      </Select.Frame>
    </Menu.Sub>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/components/tabs/Tabs.css";

import { Tabs as Base } from "@synnaxlabs/lyra/tabs";
import { Text } from "@synnaxlabs/lyra/text";
import { Note } from "@synnaxlabs/site-common/note";
import type { ReactElement } from "react";

import { sync } from "@/components/tabs/sync";

/**
 * Returns the prop that holds the slot of a tab. Astro's React SSR camelCases dashed
 * slot names.
 */
export const slotName = (key: string): string =>
  key.replace(/[-_]([a-z])/g, (_, c: string) => c.toUpperCase());

export interface TabEntry<K extends string = string> {
  tabKey: K;
  name: string;
  icon?: ReactElement;
  /** Shows only in blocks that fill its slot. */
  optional?: boolean;
}

/** The props an MDX page passes: one slot per tab, and the tab filters. */
export interface FilterProps<K extends string = string> extends Record<
  string,
  ReactElement | any
> {
  exclude?: K[];
  /** Tabs the block leaves out, each with the reason a reader sees on choosing it. */
  unavailable?: Partial<Record<K, string>>;
  /** Tabs to show first, in this order. The other tabs keep their order. */
  priority?: K[];
}

export interface TabsProps<K extends string = string> extends FilterProps<K> {
  tabs: TabEntry<K>[];
  /** Syncs the selected tab with every block on the page that shares the key. */
  queryParamKey?: string;
  /**
   * Notes each tab the block leaves out, for a reader who chooses it. A tab in
   * `unavailable` always has a note.
   */
  notesMissing?: boolean;
}

/**
 * Renders tabbed MDX slots on the server with the first tab selected. The tabs script
 * in `@/components/tabs/sync` switches them in the browser, so the component never
 * hydrates.
 */
export const Tabs = <K extends string>({
  tabs,
  queryParamKey,
  notesMissing = false,
  exclude = [],
  unavailable = {},
  priority = [],
  ...rest
}: TabsProps<K>): ReactElement => {
  const rank = (key: K): number => {
    const index = priority.indexOf(key);
    return index === -1 ? priority.length : index;
  };
  const shown = tabs
    .filter(
      ({ tabKey, optional = false }) =>
        !exclude.includes(tabKey) &&
        unavailable[tabKey] == null &&
        (!optional || rest[slotName(tabKey)] != null),
    )
    .sort((a, b) => rank(a.tabKey) - rank(b.tabKey));
  const missing = tabs.filter(
    (tab) => !shown.includes(tab) && (notesMissing || unavailable[tab.tabKey] != null),
  );
  return (
    <Base.Frame
      initialValue={shown[0].tabKey}
      {...{ [sync.QUERY_ATTRIBUTE]: queryParamKey ?? "" }}
    >
      <div className="docs-tabs__header">
        <Base.Selector sizing="content">
          {shown.map(({ tabKey, name, icon }) => (
            <Base.Tab key={tabKey} itemKey={tabKey}>
              {icon}
              <Text.Text>{name}</Text.Text>
            </Base.Tab>
          ))}
        </Base.Selector>
      </div>
      {missing.map(({ tabKey, name }) => (
        <div key={tabKey} {...{ [sync.MISSING_ATTRIBUTE]: tabKey }} hidden>
          <Note.Note variant="info">
            {`Not available in ${name}. ${unavailable[tabKey] ?? ""}`.trim()}
          </Note.Note>
        </div>
      ))}
      {shown.map(({ tabKey }) => (
        <Base.Content key={tabKey} itemKey={tabKey} keepMounted>
          {rest[slotName(tabKey)]}
        </Base.Content>
      ))}
    </Base.Frame>
  );
};

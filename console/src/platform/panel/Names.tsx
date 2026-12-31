// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Panel } from "@synnaxlabs/pluto";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useId,
  useState,
  useSyncExternalStore,
} from "react";

import { Folder, type FolderProps } from "@/platform/panel/Folder";

// The names of the tabs that are open in the window.
class Names {
  // By the place that shows the name, since a tab and the toolbar show the same one.
  private readonly names = new Map<string, [panel.TabKey, string]>();
  private readonly handlers = new Set<() => void>();

  subscribe = (handler: () => void): (() => void) => {
    this.handlers.add(handler);
    return () => this.handlers.delete(handler);
  };

  set(place: string, key: panel.TabKey, name: string): () => void {
    this.names.set(place, [key, name]);
    this.notify();
    return () => {
      this.names.delete(place);
      this.notify();
    };
  }

  isRepeated(key: panel.TabKey, name: string): boolean {
    return this.names.values().some(([k, n]) => k !== key && n === name);
  }

  private notify(): void {
    this.handlers.forEach((handler) => handler());
  }
}

const [NamesContext, useNames] = context.create<Names>({
  defaultValue: new Names(),
  displayName: "Panel.NamesContext",
});

/** Lets the open tabs below it know the names of each other. */
export const NamesProvider = ({ children }: PropsWithChildren): ReactElement => {
  const [names] = useState(() => new Names());
  return <NamesContext value={names}>{children}</NamesContext>;
};

const NAME_LINE_STYLE = { minWidth: 0 };

// Reports the name of a tab, and returns whether another open tab has it too.
const useIsNameRepeated = (key: panel.TabKey, name: string): boolean => {
  const names = useNames();
  const place = useId();
  useEffect(() => names.set(place, key, name), [names, place, key, name]);
  return useSyncExternalStore(names.subscribe, () => names.isRepeated(key, name));
};

export interface NameFolderProps extends Pick<FolderProps, "className"> {
  name: string;
  /** The folder that holds the item of the tab, or undefined for one at the top. */
  group?: FolderProps["group"] | null;
}

export interface NameLineProps extends PropsWithChildren, NameFolderProps {}

/**
 * Holds the name of the current tab. When another open tab has the same name, the
 * folder follows it, and a tooltip shows both in full.
 */
export const NameLine = ({ name, group, children }: NameLineProps): ReactElement => {
  const isRepeated = useIsNameRepeated(Panel.useTabKey(), name);
  const hasFolder = isRepeated && group != null;
  return (
    <Tooltip.Dialog location="bottom" hide={!hasFolder}>
      <Flex.Box y gap="tiny">
        <Text.Text level="small">{name}</Text.Text>
        {hasFolder && <Folder group={group} />}
      </Flex.Box>
      <Flex.Box x align="center" gap="small" style={NAME_LINE_STYLE}>
        {children}
        {hasFolder && <Folder group={group} />}
      </Flex.Box>
    </Tooltip.Dialog>
  );
};

/** The folder of the current tab, when another open tab has the same name. */
export const NameFolder = ({
  name,
  group,
  className,
}: NameFolderProps): ReactElement | null => {
  const isRepeated = useIsNameRepeated(Panel.useTabKey(), name);
  if (!isRepeated || group == null) return null;
  return <Folder group={group} className={className} />;
};

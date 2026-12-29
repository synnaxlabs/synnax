// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import {
  Children,
  createContext,
  type CSSProperties,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  use,
} from "react";

import { Panel } from "@/ui/Panel";

const HeadContext = createContext<string[]>([]);
HeadContext.displayName = "HeadContext";

export interface TableProps extends PropsWithChildren {
  /** columns is the grid-template-columns every row shares. */
  columns: string;
  /** head names each column. A phone hides it and names each value instead. */
  head: string[];
}

/**
 * Table lays rows out on one shared grid with a header row above them. On a phone, each
 * row stacks its values. The first is the title of the row, and the rest carry the name
 * of their column, except an empty value or one marked `portal-list__self-evident`.
 */
export const Table = ({ columns, head, children }: TableProps): ReactElement => (
  <Panel className="portal-list">
    <Flex.Box
      className="portal-list__row portal-list__head"
      style={{ gridTemplateColumns: columns }}
    >
      {head.map((h) => (
        <Text.Text key={h} level="small" weight={500} color={9}>
          {h}
        </Text.Text>
      ))}
    </Flex.Box>
    <HeadContext value={head}>{children}</HeadContext>
  </Panel>
);

/** label puts the name of its column before each value of a row but the title. */
const label = (values: ReactNode, head: string[]): ReactNode[] =>
  Children.toArray(values).map((value, i) => {
    const name = i === 0 ? "" : (head[i] ?? "");
    if (name === "") return value;
    return (
      <div key={name} className="portal-list__cell">
        <Text.Text level="small" weight={500} color={9} className="portal-list__label">
          {name}
        </Text.Text>
        {value}
      </div>
    );
  });

export interface RowProps extends PropsWithChildren {
  columns: string;
  /** href makes the row a link, with a caret at its end. */
  href?: string;
}

// Inline, because Lyra's size classes outrank a class on height.
const ROW_STYLE: CSSProperties = { height: "auto" };

export const Row = ({ columns, href, children }: RowProps): ReactElement => {
  const values = label(children, use(HeadContext));
  return href == null ? (
    <Flex.Box
      className="portal-list__row"
      style={{ ...ROW_STYLE, gridTemplateColumns: columns }}
    >
      {values}
    </Flex.Box>
  ) : (
    <Button.Button
      href={href}
      variant="text"
      className="portal-list__row"
      style={{ ...ROW_STYLE, gridTemplateColumns: columns }}
    >
      {values}
      <Icon.Caret.Right color={8} className="portal-list__caret" />
    </Button.Button>
  );
};

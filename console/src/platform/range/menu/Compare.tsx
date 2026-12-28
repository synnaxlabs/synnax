// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Flux } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

const { useResult: useResultPhases } = Flux.createRetrieve<
  { keys: ranger.Key[] },
  string[]
>({
  name: "child ranges",
  retrieve: async ({ client, query: { keys } }) => {
    const children = await client.ranges.retrieve({ parents: keys });
    const [first, ...rest] = keys.map((key) =>
      children
        .filter(({ parent }) => parent === key)
        .sort((a, b) => (a.timeRange.start.before(b.timeRange.start) ? -1 : 1))
        .map(({ name }) => name),
    );
    return first.filter((name) => rest.every((names) => names.includes(name)));
  },
});

export interface CompareProps {
  keys: ranger.Key[];
  /** Compares the ranges from their start, or from their child range of one name. */
  onCompare: (phase?: string) => void;
}

/**
 * Compares ranges in a new plot. When each of them has a child range of the same name,
 * such as a burn, the comparison can start there.
 */
export const Compare = ({ keys, onCompare }: CompareProps): ReactElement => {
  const { data: phases = [] } = useResultPhases({ keys });
  if (phases.length === 0)
    return (
      <Menu.Item itemKey="compare" onClick={() => onCompare()}>
        <Icon.Align.Left />
        Compare
      </Menu.Item>
    );
  return (
    <Menu.Sub itemKey="compare" textValue="Compare">
      <Menu.SubTrigger>
        <Icon.Align.Left />
        Compare
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Compare">
        <Menu.Menu gap="small">
          <Menu.Item itemKey="start" onClick={() => onCompare()}>
            <Icon.Range />
            From the start
          </Menu.Item>
          {phases.map((name) => (
            <Menu.Item key={name} itemKey={name} onClick={() => onCompare(name)}>
              <Icon.Time />
              From {name}
            </Menu.Item>
          ))}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};

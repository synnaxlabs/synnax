// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/OtherWriters.css";

import type { channel, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, Task } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { useRegistry } from "@/platform/task/registry";
import { useKey } from "@/platform/task/useKey";

/** @returns whether a task writes the channel from an entry that is enabled. */
const writes = ({ id, direction, points }: channel.Use): boolean =>
  id.type === "task" &&
  direction === "write" &&
  (points.length === 0 || points.some(({ disabled }) => !disabled));

/** @returns whether a task other than the one with the key writes the channel. */
export const hasOtherWriter = (
  uses: readonly channel.Use[],
  taskKey: task.Key | null,
): boolean => uses.some((use) => writes(use) && use.id.key !== taskKey);

const useWriters = (uses: readonly channel.Use[]): task.Task[] => {
  const taskKey = useKey();
  const keys = uses.flatMap((use) =>
    writes(use) && use.id.key !== taskKey ? [use.id.key] : [],
  );
  const { data = [] } = Task.useResultMultiple(
    keys.length === 0 ? null : { where: { key: { in: keys } } },
  );
  return data;
};

/**
 * @returns the names of the other tasks that write a channel which the task of the form
 * writes too. A deploy can take the channel from them. Empty for the key 0.
 */
export const useOtherWriters = (key: channel.Key): string[] => {
  const taskKey = useKey();
  const { data } = Channel.useResult(key === 0 ? null : { key, includeUses: true });
  const uses = data?.uses ?? [];
  const isOwn = uses.some((use) => writes(use) && use.id.key === taskKey);
  return useWriters(isOwn ? uses : []).map(({ name }) => name);
};

/** @returns a sentence on what deploying the task can do with the other writers. */
export const describeOtherWriters = (writers: readonly string[]): string =>
  `Deploying this task can take it from ${strings.naturalLanguageJoin([...writers])}`;

export interface OtherWritersProps {
  channel: channel.Channel;
}

/** The other tasks that write a channel, at the end of its list item. */
export const OtherWriters = ({
  channel: { uses = [] },
}: OtherWritersProps): ReactElement | null => {
  const { getIcon } = useRegistry();
  const writers = useWriters(uses);
  if (writers.length === 0) return null;
  return (
    <Flex.Box x el="span" className={CSS.BE("task", "other-writers")}>
      {writers.map(({ key, name, type }) => (
        <Text.Text
          key={key}
          el="span"
          level="small"
          color={9}
          gap="small"
          overflow="fade"
        >
          {getIcon(type)}
          {name}
        </Text.Text>
      ))}
    </Flex.Box>
  );
};

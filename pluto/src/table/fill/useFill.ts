// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { strings } from "@synnaxlabs/x";

import { Synnax } from "@/synnax";
import { type Extent, planOf, sourcesOf } from "@/table/fill/plan";
import { useGetCurrent, useSingleDispatch } from "@/table/queries";
import { Scope } from "@/table/scope";

// More names than this do not fit in a toast.
const MAX_LISTED = 4;

/** @returns the channels with each of the names. */
export const byName = (
  names: string[],
  channels: channel.Payload[],
): Map<string, channel.Payload[]> => {
  const groups = Map.groupBy(channels, ({ name }) => name);
  return new Map(names.map((name) => [name, groups.get(name) ?? []]));
};

const describeMissing = (missing: string[][]): string => {
  const listed = missing
    .slice(0, MAX_LISTED)
    .map((names) => names.map((name) => `\`${name}\``).join(" or "));
  const rest = missing.length - listed.length;
  if (rest > 0) listed.push(`${rest} more`);
  return `There is no single match for ${strings.naturalLanguageJoin(listed)}. Set the channels of these cells by hand.`;
};

export interface FillOptions extends Extent {
  /** The cells to repeat. */
  selected: string[];
  /** @returns whether the fill still applies once its channels are looked up. */
  isCurrent: () => boolean;
}

/**
 * @returns a function that fills the table in scope as {@link planOf} lays it out, in
 * one undo step. A warning lists the channels that it could not find. It resolves to
 * the source cells and the cells that it changed, or to null when it changed none.
 */
export const useFill = (): ((options: FillOptions) => Promise<string[] | null>) => {
  const client = Synnax.use();
  const getCurrent = useGetCurrent({ key: Scope.use() });
  const dispatch = useSingleDispatch();
  const handleError = Status.useAsyncErrorHandler();
  const addStatus = Status.useAdder();
  return async (options) => {
    let block: string[] | null = null;
    await handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot fill cells: no Core connected.");
      // An edit that lands during the lookups must not change what the preview showed.
      const current = getCurrent();
      if (current == null) return;
      const { selected, isCurrent } = options;
      const held = await client.channels.retrieve(sourcesOf(current, selected));
      const base = { ...options, sources: new Map(held.map((ch) => [ch.key, ch])) };
      const { names = [] } = planOf(current, { ...base, named: new Map() }) ?? {};
      const found =
        names.length === 0
          ? []
          : await client.channels.retrieve({ where: { name: { in: names } } });
      const plan = planOf(current, { ...base, named: byName(names, found) });
      if (plan == null || plan.cells.length === 0 || !isCurrent()) return;
      const { actions, cells, missing } = plan;
      dispatch(actions);
      const filled = cells.map(({ key }) => key);
      block = options.count > 0 ? [...selected, ...filled] : [...filled, ...selected];
      if (missing.length === 0) return;
      addStatus({
        variant: "warning",
        message: `${strings.count(missing.length, "channel")} not set`,
        description: describeMissing(missing),
      });
    }, "Failed to fill cells");
    return block;
  };
};

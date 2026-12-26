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
import { Theming } from "@synnaxlabs/lyra/theming";

import { Synnax } from "@/synnax";
import { entriesOf } from "@/table/drop/entries";
import { type PlannedCell, planOf, type PlanOptions } from "@/table/drop/plan";
import { useGetCurrent, useSingleDispatch } from "@/table/queries";
import { Scope } from "@/table/scope";

// The width of a character in a channel name, in multiples of its font size.
const CHARACTER = 0.6;
// The room beside text, in multiples of the base size.
const ROOM = 4;
// A longer name wraps.
const MAX_WIDTH = 280;

/** @returns a function that estimates the width in px that a column needs for text. */
export const useWidthOf = (): PlanOptions["widthOf"] => {
  const { sizes, typography } = Theming.use();
  return ({ value, level }) => {
    const { size } = typography[level];
    const width = (value.length * CHARACTER * size + ROOM) * sizes.base;
    return Math.min(MAX_WIDTH, Math.ceil(width));
  };
};

/** The place of a cell, and the words for what it loses. */
export type Loss = Pick<PlannedCell, "x" | "y" | "lost">;

/**
 * Asks whether cells can lose content. It reads the losses again after the answer,
 * because the table can change while it asks.
 * @returns whether they can, which is true when no cell loses any.
 */
export type ConfirmLosses = (read: () => Loss[]) => Promise<boolean>;

export interface UseChannelsParams {
  /** Without it, a drop does nothing. */
  confirm?: ConfirmLosses;
  /** Receives the cells that a drop changed. */
  onDrop: (cells: string[]) => void;
}

/**
 * @returns a function that drops channels on the table in scope, as
 * {@link planOf} lays them out, in one undo step.
 */
export const useChannels = ({
  confirm,
  onDrop,
}: UseChannelsParams): ((
  keys: channel.Key[],
  options: Pick<PlanOptions, "target" | "selected">,
) => void) => {
  const client = Synnax.use();
  const getCurrent = useGetCurrent({ key: Scope.use() });
  const dispatch = useSingleDispatch();
  const widthOf = useWidthOf();
  const handleError = Status.useErrorHandler();
  return (keys, options) =>
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot drop channels: no Core connected.");
      const retrieved = new Map(
        (await client.channels.retrieve(keys)).map((ch) => [ch.key, ch]),
      );
      const entries = entriesOf(keys.flatMap((k) => retrieved.get(k) ?? []));
      if (entries.length === 0) return;
      const plan = () => {
        const current = getCurrent();
        return current == null
          ? null
          : planOf(current, entries, { ...options, widthOf });
      };
      const read = () => plan()?.cells.filter(({ lost }) => lost.length > 0) ?? [];
      if ((await confirm?.(read)) !== true) return;
      const final = plan();
      if (final == null) return;
      dispatch(final.actions);
      onDrop(final.cells.map(({ key }) => key));
    }, "Failed to drop channels");
};

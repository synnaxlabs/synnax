// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, type table } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { strings, unique } from "@synnaxlabs/x";

import { Synnax } from "@/synnax";
import type { ConfirmLosses, Loss } from "@/table/change";
import { Drop } from "@/table/drop";
import { describeMissing, findByName } from "@/table/names";
import {
  entryOf,
  type ListPlanOptions,
  namesInList,
  parse,
  type Plan,
  planListOf,
  planOf,
  type TextCell,
} from "@/table/paste/plan";
import { targetsOf } from "@/table/paste/targets";
import { type KeyParams, useRead, useSingleDispatch } from "@/table/queries";

// A column copied whole in a spreadsheet can hold a million rows.
const MAX_CELLS = 5_000;

type Planner = (
  t: table.Table,
  block: TextCell[],
  options: ListPlanOptions,
) => Plan | null;

/** A pasted list in which each line names one channel. */
export interface NameList {
  /** How many channels it names. */
  count: number;
  /** @returns the content that cells lose when the list goes in as channels. */
  read: () => Loss[];
}

/**
 * Asks whether a pasted list of names goes in as channels or as text.
 * @returns the answer, or null when the person cancels the paste.
 */
export type ChooseList = (list: NameList) => Promise<"channels" | "text" | null>;

export interface UseTextParams extends KeyParams {
  /** Asks before a pasted name removes content. Without it, the content goes. */
  confirmLosses?: ConfirmLosses;
  /** Without it, a list of names goes in as text. */
  chooseList?: ChooseList;
  /** Receives every cell that a paste covers. */
  onPaste?: (cells: string[]) => void;
}

/**
 * @returns a function that pastes text from another program on the selected cells, in
 * one undo step. {@link planOf} says what each cell takes. A list of channel names can
 * go in as channels, as {@link planListOf} lays them out.
 */
export const useText = ({
  key,
  confirmLosses,
  chooseList,
  onPaste,
}: UseTextParams): ((text: string, selected: string[]) => void) => {
  const client = Synnax.use();
  const getCurrent = useRead({ key });
  const dispatch = useSingleDispatch({ key });
  const widthOf = Drop.useNameWidth();
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  const warn = (message: string, description: string): void =>
    addStatus({ variant: "warning", message, description });

  const paste = async (text: string, selected: string[]): Promise<void> => {
    if (client == null)
      throw new DisconnectedError("Cannot paste cells: no Core connected.");
    const block = parse(text);
    const before = getCurrent();
    if (before == null) return;
    // A whole column of a spreadsheet is too long to lay out.
    const { length: count } =
      block.length > MAX_CELLS ? block : targetsOf(before, block, selected);
    if (count === 0) return;
    if (count > MAX_CELLS) {
      warn(
        "Too many cells to paste",
        `A paste of text fills up to ${MAX_CELLS.toLocaleString()} cells. Paste a smaller block.`,
      );
      return;
    }
    const { names, hasText } = planOf(before, block, { selected, named: new Map() });
    const list = chooseList != null && hasText ? namesInList(block) : [];
    const named = await findByName(client, unique.unique([...names, ...list]));
    // The table can change during the lookup or a question, so each step reads it.
    const planWith = (plan: Planner) => (): Plan | null => {
      const current = getCurrent();
      return current == null
        ? null
        : plan(current, block, { selected, named, widthOf });
    };
    const read = (plan: () => Plan | null) => () => plan()?.losses ?? [];

    const isNames = list.length > 0 && list.every((n) => entryOf(n, named) != null);
    const asChannels = planWith(planListOf);
    let choice: Awaited<ReturnType<ChooseList>> = "text";
    if (isNames && chooseList != null)
      choice = await chooseList({ count: list.length, read: read(asChannels) });
    if (choice == null) return;
    const plan = choice === "channels" ? asChannels : planWith(planOf);
    // The question about the list names what the channels remove, so one is enough.
    if (choice === "text" && (await confirmLosses?.(read(plan))) === false) return;

    const final = plan();
    if (final == null) return;
    const { actions, cells, missing } = final;
    if (actions.length > 0) dispatch(actions);
    onPaste?.(cells);
    if (missing.length === 0) return;
    warn(
      `${strings.count(missing.length, "channel")} not set`,
      describeMissing(missing.map((name) => [name])),
    );
  };

  return (text, selected) =>
    handleError(async () => await paste(text, selected), "Failed to paste cells");
};

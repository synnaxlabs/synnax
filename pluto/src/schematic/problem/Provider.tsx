// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useMemoArray } from "@synnaxlabs/lyra/memo";
import { deep, primitive, unique } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useState,
} from "react";

import { Calculation } from "@/calculation";
import { Channel } from "@/channel";
import type { Flux } from "@/flux";
import { Rack } from "@/rack";
import { Node } from "@/schematic/node";
import {
  type Cause,
  isConnected,
  isWorking,
  type Records,
  resolve,
  writersOf,
} from "@/schematic/problem/resolve";
import { Synnax } from "@/synnax";
import { Task } from "@/task";

const NONE: Cause[] = [];
const Context = createContext(NONE);
Context.displayName = "Schematic.ProblemContext";

/**
 * @returns why symbols of the schematic have no good data, the cause that touches the
 * most symbols first. It is empty while nothing is wrong, and while a person edits.
 */
export const useCauses = (): Cause[] => use(Context);

const sorted = (keys: channel.Key[]): channel.Key[] =>
  unique.unique(keys).sort((a, b) => a - b);

// The records of one question, or undefined while its answer is on the way. A question
// that nobody asks has none, and so has one that failed: a symbol then says only what
// it sees.
const answerOf = <T,>({ variant, data }: Flux.Result<T[]>): T[] | undefined =>
  variant === "loading" ? undefined : (data ?? []);

// useRecords asks the Core about the channels, each kind of record in one request for
// them all. It returns undefined until every answer is there.
const useRecords = (
  keys: readonly channel.Key[],
): Omit<Records, "connection"> | undefined => {
  const calculations = answerOf(
    Calculation.useResultMultiple(
      keys.length > 0 ? { where: { output: { in: [...keys] } } } : null,
    ),
  );
  // The inputs of a calculation go stale with its output, so one request reads both.
  const read = useMemoArray(
    calculations == null
      ? []
      : sorted([...keys, ...calculations.flatMap(({ reads }) => reads ?? [])]),
  );
  const channels = answerOf(
    Channel.useResultMultiple(
      read.length > 0 ? { where: { key: { in: [...read] } }, includeUses: true } : null,
    ),
  );
  const writers = useMemoArray(
    unique.unique((channels ?? []).flatMap(writersOf)).sort(),
  );
  const tasks = answerOf(
    Task.useResultMultiple(
      writers.length > 0 ? { where: { key: { in: [...writers] } } } : null,
    ),
  );
  const down = useMemoArray(
    unique
      .unique((tasks ?? []).flatMap((t) => (isWorking(t) ? [] : (t.rack ?? []))))
      .sort((a, b) => a - b),
  );
  const racks = answerOf(
    Rack.useResultMultiple(
      down.length > 0 ? { where: { key: { in: [...down] } } } : null,
    ),
  );
  if (calculations == null || channels == null || tasks == null || racks == null)
    return undefined;
  return { calculations, channels, tasks, racks };
};

const NO_KEYS: channel.Key[] = [];

export interface ProviderProps extends PropsWithChildren {
  /** Whether the schematic shows. The Core is not asked while it does not. */
  visible: boolean;
  /** Whether a person edits the schematic, which shows no causes. */
  editable: boolean;
}

/**
 * Provider finds why the symbols inside it have no good data. Render it inside
 * `Node.Indicator.Provider`, which holds what each symbol sees.
 */
export const Provider = ({
  visible,
  editable,
  children,
}: ProviderProps): ReactElement => {
  const reports = Node.Indicator.useReports();
  const connection = Synnax.useConnectionStatus();
  // The question only grows, so a channel that recovers, or that comes and goes, sends
  // no new request.
  const [asked, setAsked] = useState(NO_KEYS);
  const lost = [...reports.values()].flatMap(({ stale, missing }) => [
    ...stale,
    ...missing,
  ]);
  const keys = sorted([...asked, ...lost.filter((key) => primitive.isNonZero(key))]);
  if (keys.length > asked.length) setAsked(keys);
  const asks = visible && !editable && isConnected(connection);
  const records = useRecords(asks ? keys : NO_KEYS);
  // The last causes stay until the next answer, so the count never jumps.
  const [causes, setCauses] = useState(NONE);
  let found = causes;
  if (editable || (visible && reports.size === 0)) found = NONE;
  else if (visible && records != null)
    found = resolve(reports, { connection, ...records });
  // A status can arrive again with the same text, and no reader has to draw for it.
  if (!deep.equal(found, causes)) setCauses(found);
  return <Context value={causes}>{children}</Context>;
};

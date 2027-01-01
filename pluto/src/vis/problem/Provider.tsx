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
  useLayoutEffect,
  useState,
} from "react";

import { Calculation } from "@/calculation";
import { Channel } from "@/channel";
import type { Flux } from "@/flux";
import { Rack } from "@/rack";
import { Synnax } from "@/synnax";
import { Task } from "@/task";
import { GRACE, StoreContext, useReportsOf } from "@/vis/problem/report";
import { Reports } from "@/vis/problem/reports";
import {
  type Cause,
  isConnected,
  isWorking,
  type Records,
  resolve,
  writersOf,
} from "@/vis/problem/resolve";

const NONE: Cause[] = [];
const Context = createContext(NONE);
Context.displayName = "Problem.Context";

/**
 * @returns why parts of the view have no good data, the cause that touches the most
 * parts first. It is empty while nothing is wrong, and while a person edits.
 */
export const useCauses = (): Cause[] => use(Context);

const sorted = (keys: number[]): number[] => unique.unique(keys).sort((a, b) => a - b);

// The records of one question, or undefined while its answer is on the way. A question
// that nobody asks has none, and so has one that failed: a part then says only what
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
    sorted((tasks ?? []).flatMap((t) => (isWorking(t) ? [] : (t.rack ?? [])))),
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
  /** Whether the view shows. A hidden one keeps its causes and asks nothing. */
  visible: boolean;
  /** Whether a person edits the view, which shows no causes. */
  editable: boolean;
}

/** Provider holds what is wrong with the parts inside it, and finds why. */
export const Provider = ({
  visible,
  editable,
  children,
}: ProviderProps): ReactElement => {
  const [store] = useState(Reports.createStore);
  // A view that shows takes a moment to draw its parts, and a hidden one can drop them.
  // It is a layout effect, so no reader sees the reports of a view that just hid.
  useLayoutEffect(() => {
    const release = store.wait();
    if (!visible) return release;
    const timeout = setTimeout(release, GRACE.milliseconds);
    return () => {
      clearTimeout(timeout);
      release();
    };
  }, [store, visible]);
  const reports = useReportsOf(store);
  const connection = Synnax.useConnectionStatus();
  // The question only grows, so a channel that recovers, or that comes and goes, sends
  // no new request.
  const [asked, setAsked] = useState(NO_KEYS);
  // A large table gives all of its cells the few reports of its channels.
  const lost = [...new Set(reports.values())].flatMap(
    ({ stale, missing, unmatched }) => [...stale, ...missing, ...unmatched],
  );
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
  return (
    <StoreContext value={store}>
      <Context value={causes}>{children}</Context>
    </StoreContext>
  );
};

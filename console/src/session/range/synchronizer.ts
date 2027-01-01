// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, NotFoundError, type ranger } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { staticWindow, TimeRange } from "@synnaxlabs/x";

import {
  type Action,
  clearStaticWindows,
  remove,
  type StoreState,
} from "@/session/range/slice";
import type { Synchronizer } from "@/session/synchronizer";

const syncRanges: Synchronizer.Callbacks<StoreState, Action> = {
  reconcile: async ({ client, store, ended }) => {
    const keys = store.getState().range.ranges.map(({ key }) => key);
    if (keys.length === 0) return;
    const found = await client.ranges.retrieve({ key: keys });
    if (ended()) return;
    const foundKeys = new Set(found.map(({ key }) => key));
    const missing = keys.filter((key) => !foundKeys.has(key));
    if (missing.length > 0) store.dispatch(remove({ keys: missing }));
  },
  // A rename or a retime needs no answer here: the session keeps only the key, and
  // reads the rest from the Core.
  listen: ({ client, store }) =>
    client.ranges.onDelete((key) => store.dispatch(remove({ keys: [key] }))),
};

const REWRITE_FAILED = { name: "Line plot", message: "Failed to update static ranges" };

// Desktop 1.0 stored the key of a range kept only in the Console on a line plot. The
// Core cannot resolve the key, so the plot shows the range's window instead. A plot
// deleted meanwhile counts as done. A plot the user cannot update, or a failed send,
// leaves the rewrite to a later pass, as only this session holds the windows.
const useRewriteStaticKeys = (): Synchronizer.Callbacks<StoreState, Action> => {
  const handleError = Status.useErrorHandler();
  return {
    reconcile: async ({ client, store, ended }) => {
      const { staticWindows } = store.getState().range;
      const windows = new Map<string, ranger.Ref>(
        Object.entries(staticWindows).map(([key, tr]) => [
          key,
          { variant: "window", window: staticWindow(new TimeRange(tr)) },
        ]),
      );
      if (windows.size === 0) return;
      const grantee = await client.users.current.retrieve();
      const plots = await client.linePlots.retrieve({});
      let skipped = false;
      const errors: unknown[] = [];
      await Promise.all(
        plots.map(async ({ key, ranges }) => {
          const actions = ranges.flatMap((range) => {
            const window = range.variant === "key" ? windows.get(range.key) : undefined;
            if (window == null) return [];
            return [
              lineplot.removeRange({ range }),
              lineplot.addRange({ range: window }),
            ];
          });
          if (actions.length === 0) return;
          const updatable = await client.access.granted.retrieve(grantee, {
            objects: lineplot.resourceID(key),
            action: "update",
          });
          if (!updatable) {
            skipped = true;
            return;
          }
          try {
            await client.linePlots.send(key, actions);
          } catch (e) {
            if (!NotFoundError.matches(e)) errors.push(e);
          }
        }),
      );
      if (ended()) return;
      if (errors.length > 0) handleError(errors[0], REWRITE_FAILED);
      else if (!skipped) store.dispatch(clearStaticWindows());
    },
  };
};

export const SYNCHRONIZERS: Synchronizer.Synchronizers<StoreState, Action> = [
  { name: "sync ranges", use: () => syncRanges },
  { name: "rewrite static range keys", use: useRewriteStaticKeys },
];

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { lineplot } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";

import { LinePlot } from "@/platform/lineplot";
import { Origin } from "@/platform/origin";
import { Session } from "@/session";

/**
 * @returns a function that opens a new line plot of the ranges with the given keys. A
 * relative time mode draws each range from its start, to compare the ranges. With a
 * phase, it draws each range from the start of its child range with that name.
 */
export const useAddToNewPlot = (): ((
  keys: string[],
  timeMode?: lineplot.TimeMode,
  phase?: string,
) => void) => {
  const handleError = Status.useErrorHandler();
  const client = Synnax.use();
  const create = LinePlot.useCreate();
  const dispatch = Session.useDispatch();
  const cores = Origin.useAll();
  return (keys, timeMode, phase) => {
    if (client == null) return;
    const relative = timeMode === "relative";
    handleError(
      async () => {
        const ranges = await client.ranges.retrieve(keys);
        const phases =
          phase == null
            ? []
            : (await client.ranges.retrieve({ parents: keys })).filter(
                ({ name }) => name === phase,
              );
        const ofSameName = Origin.ofSameNames(ranges, cores);
        const names = strings.naturalLanguageJoin(
          ranges.map(({ key, name }) => {
            const core = ofSameName.get(key);
            return core == null ? name : `${name} (${core})`;
          }),
          "range",
        );
        create({
          name: relative ? `Compare ${names}` : `Plot for ${names}`,
          ranges: ranges.map(({ key }) => ({
            variant: "key",
            key,
            t0: phases.find(({ parent }) => parent === key)?.timeRange.start,
          })),
          axes: {
            x1: { key: "x1", kind: { type: "time", mode: timeMode ?? "absolute" } },
          },
        });
        // The new plot has no channel yet, so the place to pick one opens with it.
        if (relative) dispatch(Session.Nav.showBottom({}));
      },
      relative ? "Failed to compare ranges" : "Failed to add ranges to plot",
    );
  };
};

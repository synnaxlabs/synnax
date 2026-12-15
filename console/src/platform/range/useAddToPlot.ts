// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, lineplot, type ranger } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { Panel } from "@/platform/panel";

/** @returns a function that adds ranges to a line plot, then shows the plot. */
export const useAddToPlot = (): ((
  plot: lineplot.Key,
  ranges: ranger.Key[],
) => void) => {
  const client = Synnax.use();
  const openTab = Panel.useOpenTab();
  const handleError = Status.useErrorHandler();
  return (plot, ranges) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await client.lineplots.dispatch(
        plot,
        ranges.map((key) => lineplot.addRange({ range: { variant: "key", key } })),
      );
      openTab({ variant: "resource", resource: lineplot.resourceID(plot) });
    }, "Failed to add ranges to plot");
};

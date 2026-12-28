// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { lineplot, ranger } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { LinePlot } from "@/platform/lineplot";
import { useAddToPlot } from "@/platform/range/useAddToPlot";

export interface AddToPlotProps {
  ranges: ranger.Range[];
}

/** Adds the ranges to a line plot open in the panel. Absent with none open. */
export const AddToPlot = ({ ranges }: AddToPlotProps): ReactElement => {
  const addToPlot = useAddToPlot();
  const keys = ranges.map((r) => r.key);
  const isAdded = ({ ranges: shown }: lineplot.LinePlot): boolean =>
    keys.every((key) => shown.some((ref) => ref.variant === "key" && ref.key === key));
  return (
    <LinePlot.AddToPlot isAdded={isAdded} onAdd={(plot) => addToPlot(plot, keys)} />
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef, useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { type ReactElement, useEffect, useRef } from "react";

import { Aether } from "@/aether";
import { useViewport } from "@/lineplot/Frame";
import { measure } from "@/lineplot/measure/aether";
import type { Viewport } from "@/viewport";
import { Canvas } from "@/vis/canvas";

/** Picks the first point of the measure. */
export const FIRST_POINT_COMMAND = "lineplot_measure_first_point";
/** Picks the second point of the measure. */
export const SECOND_POINT_COMMAND = "lineplot_measure_second_point";

export interface MeasureProps extends Aether.ComponentProps {
  mode?: measure.Mode;
  onModeChange?: (mode: measure.Mode) => void;
  /** True when x is a span from a zero, shown as T+ time. */
  relative?: boolean;
}

export const Measure = ({
  aetherKey,
  mode = "one",
  onModeChange,
  relative = false,
}: MeasureProps): ReactElement => {
  const cKey = useUniqueKey(aetherKey);
  // A lifecycle with no React state: main writes every field, and the pointer reaches
  // the worker on its own.
  const { setState } = Aether.useLifecycle({
    aetherKey: cKey,
    type: measure.Measure.TYPE,
    schema: measure.measureStateZ,
    initialState: { one: null, two: null, mode, relative },
  });

  useEffect(() => setState((p) => ({ ...p, mode, relative })), [mode, relative]);

  const toCanvas = Canvas.useToCanvas();
  const measureModeRef = useSyncedRef(mode);
  const placed = useRef<Record<measure.Mode, boolean>>({ one: false, two: false });

  const handleClick: Viewport.UseHandler = ({ mode, cursor }): void => {
    const measureMode = measureModeRef.current;
    if (mode === "click") {
      const point = toCanvas(cursor);
      setState((p) => ({ ...p, [measureMode]: point }));
      const moveToTwo = measureMode === "one" && !placed.current.two;
      const moveToOne = measureMode === "two" && !placed.current.one;
      placed.current[measureMode] = true;
      if (moveToTwo || moveToOne) onModeChange?.(moveToTwo ? "two" : "one");
    }
  };

  useViewport(handleClick, "Measure.Measure");

  return (
    <>
      {onModeChange != null && (
        <>
          <Shortcut.Handler
            command={FIRST_POINT_COMMAND}
            onRun={() => onModeChange("one")}
          />
          <Shortcut.Handler
            command={SECOND_POINT_COMMAND}
            onRun={() => onModeChange("two")}
          />
        </>
      )}
    </>
  );
};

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
import { xy } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef } from "react";

import { Aether } from "@/aether";
import { useViewport } from "@/lineplot/Frame";
import { measure } from "@/lineplot/measure/aether";
import type { Viewport } from "@/viewport";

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
  const [, state, setState] = Aether.use({
    aetherKey: cKey,
    type: measure.Measure.TYPE,
    schema: measure.measureStateZ,
    initialState: { hover: null, one: null, two: null, mode, relative },
  });

  useEffect(() => setState((p) => ({ ...p, mode, relative })), [mode, relative]);

  const ref = useRef<HTMLSpanElement>(null);

  const measureModeRef = useSyncedRef(mode);
  const hasSecondRef = useSyncedRef(state.two != null);
  const hasFirstRef = useSyncedRef(state.one != null);

  const handleClick: Viewport.UseHandler = ({ mode, cursor }): void => {
    const measureMode = measureModeRef.current;
    if (mode === "click") {
      const isOne = measureMode === "one";
      const isTwo = measureMode === "two";
      setState((p) => ({ ...p, [measureMode]: cursor }));
      const moveToTwo = isOne && !hasSecondRef.current;
      const moveToOne = isTwo && !hasFirstRef.current;
      if (moveToTwo || moveToOne)
        // Add a small delay to allow the Aether state to propagate. This ensures
        // that we don't accidentally clear the new point state we just set.
        setTimeout(() => onModeChange?.(moveToTwo ? "two" : "one"), 10);
    }
  };

  useViewport(handleClick, "Measure.Measure");

  const handleMove = (e: MouseEvent): void =>
    setState((p) => ({ ...p, hover: xy.construct(e) }));

  const handleLeave = (): void => {
    setState((p) => ({ ...p, hover: null }));
  };

  useEffect(() => {
    if (ref.current === null) return;
    const parent = ref.current.parentElement;
    if (parent == null) return;
    parent.addEventListener("mousemove", handleMove);
    parent.addEventListener("mouseleave", handleLeave);
    return () => {
      parent.removeEventListener("mousemove", handleMove);
      parent.removeEventListener("mouseleave", handleLeave);
    };
  }, [handleMove, handleLeave]);

  return (
    <>
      <span ref={ref} />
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

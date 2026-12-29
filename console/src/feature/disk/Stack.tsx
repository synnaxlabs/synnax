// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/disk/Stack.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow, useResize } from "@synnaxlabs/lyra/hooks";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Synnax } from "@synnaxlabs/pluto";
import { dimensions, type TimeRange } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { loadStack, type Top } from "@/feature/disk/data";
import type { LightProps } from "@/feature/disk/marks";
import { CSS } from "@/platform/css";
import { SavedData } from "@/platform/saved-data";

const B = "disk-stack";

const HEADROOM = 1.08;
const TOP = 4;
const NO_BARS: SavedData.Bar[] = [];

export interface StackProps extends LightProps {
  tops: Top[];
  stored: TimeRange;
  /** Why the sizes of the items did not load again. */
  error?: Error;
  retry: () => void;
}

/** Shows the saved data over time, split by the items at the top. */
export const Stack = ({
  tops,
  stored,
  error: sizesError,
  retry: retrySizes,
  lit,
  onLight,
}: StackProps): ReactElement => {
  const client = Synnax.use();
  const now = useNow(Telem.Text.nextMidnight);
  const [size, setSize] = useState<dimensions.Dimensions>(dimensions.ZERO);
  const [pointer, setPointer] = useState<SavedData.Point>();
  const resizeRef = useResize<HTMLDivElement>((_, el) =>
    setSize({ width: el.clientWidth, height: el.clientHeight }),
  );
  const layoutOf = (view: SavedData.View): SavedData.Layout =>
    SavedData.createLayout(view, TOP, size.width, size.height);
  const view = SavedData.viewFor(stored);
  const { left, right } = layoutOf(view);
  // A channel that moves to another folder changes the sizes, but not their total.
  const sizes = tops.map(({ key, size }) => `${key} ${size}`).join();
  const { last, error, retry } = SavedData.useLoaded(
    client == null || right <= left
      ? null
      : `${sizes} ${view.start} ${view.end} ${right - left}`,
    async () => await loadStack(client!, tops, view, right - left),
  );
  const bars = last?.bars ?? NO_BARS;
  const layout = layoutOf(last?.view ?? view);
  const most = Math.max(0, ...bars.map(({ size }) => size)) * HEADROOM;
  let over: SavedData.Bar | undefined;
  if (pointer != null && pointer.y <= layout.bottom)
    over = bars.find((bar) => {
      const { left, right } = SavedData.extentOf(layout, bar);
      return pointer.x >= left && pointer.x < right;
    });
  /** @returns where the part of an item starts and ends in the bar. */
  const partOf = (index: number, { parts }: SavedData.Bar): [number, number] => {
    let from = 0;
    for (let i = 0; i < index; i++) from += parts.get(tops[i].key) ?? 0;
    return [from, from + (parts.get(tops[index].key) ?? 0)];
  };
  return (
    <Flex.Box y gap="medium" className={CSS.B(B)}>
      <Flex.Box x align="center" gap="large">
        <SavedData.Caption
          timeline={{
            step: last?.step,
            error: error ?? sizesError,
            retry: () => {
              if (error != null) retry();
              if (sizesError != null) retrySizes();
            },
          }}
        />
      </Flex.Box>
      <div
        ref={resizeRef}
        role="group"
        aria-label="Saved data over time"
        className={CSS.BE(B, "surface")}
        onPointerMove={({ currentTarget, clientX, clientY }) => {
          const { left, top } = currentTarget.getBoundingClientRect();
          setPointer({ x: clientX - left, y: clientY - top });
        }}
        onPointerLeave={() => setPointer(undefined)}
      >
        {last != null && (
          <svg width={size.width} height={size.height}>
            <SavedData.Axes timeline={{ layout, most }}>
              {over != null && <SavedData.Over layout={layout} view={over} />}
              {tops.map(({ key, color }, i) => (
                <g
                  key={key}
                  className={CSS.cls(
                    CSS.BE(B, "part"),
                    lit != null && lit !== key && CSS.BEM(B, "part", "dimmed"),
                  )}
                  onPointerEnter={() => onLight(key)}
                  onPointerLeave={() => onLight(undefined)}
                >
                  <SavedData.Bars
                    timeline={{ layout, bars, most }}
                    color={color}
                    partOf={(bar) => partOf(i, bar)}
                  />
                </g>
              ))}
            </SavedData.Axes>
          </svg>
        )}
        {over != null && last != null && (
          <SavedData.Card timeline={{ pointer, size }} tall>
            <strong className={CSS.BE(B, "line")}>
              {SavedData.nameBin(over, last.step, now)}
              {over.size > 0 && <b>{SavedData.nameSize(over.size)}</b>}
            </strong>
            {over.size === 0 && <span>No saved data</span>}
            {tops
              .filter(({ key }) => (over.parts.get(key) ?? 0) > 0)
              .toReversed()
              .map(({ key, name, color }) => (
                <SavedData.Swatch key={key} color={color}>
                  <span className={CSS.BE(B, "line")}>
                    {name}
                    <b>{SavedData.nameSize(over.parts.get(key) ?? 0)}</b>
                  </span>
                </SavedData.Swatch>
              ))}
          </SavedData.Card>
        )}
      </div>
    </Flex.Box>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { box, type location, type notation, text, xy } from "@synnaxlabs/x";
import { useNodesStore } from "@xyflow/react";
import type { ComponentPropsWithoutRef, ReactElement } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { size } from "@/schematic/node/common/size";
import { Primitive } from "@/schematic/node/general/value/primitive";
import { telem } from "@/telem/aether";
import { Value } from "@/vis/value";

// The level that a new value stores, and a width that holds "Open" and "Closed" at it,
// so a valve that moves does not resize its readout.
const LEVEL: text.Level = "h4";
const UNITS_LEVEL = text.downLevel(LEVEL);
const INLINE_SIZE = 82;
const HEIGHT = Component.HEIGHTS[size.BY_LEVEL[LEVEL]];
// A word sits in the middle of its box. A number starts at the left, so its digits keep
// their places as it changes.
const CENTER = { x: "center", y: "center" } as const;

interface ContentProps {
  nodeKey: string;
  /** The channel that the readout shows as a number when it has no name to show. */
  channel: channel.Key;
  /** The name of the state. Null shows the number on the channel. */
  name: string | null;
  units?: string;
  precision?: number;
  notation?: notation.Notation;
  stalenessTimeout?: number;
  /** Names what places the body in its node, such as its insets. */
  layout: string;
}

interface InternalProps
  extends
    ContentProps,
    Omit<ComponentPropsWithoutRef<"div">, keyof ContentProps | "children"> {}

const Internal = ({
  nodeKey,
  channel,
  name,
  units = "",
  precision,
  notation,
  stalenessTimeout,
  layout,
  className,
  ...rest
}: InternalProps): ReactElement => {
  const x = useNodesStore(
    (s) => s.nodeLookup.get(nodeKey)?.internals.positionAbsolute.x ?? 0,
  );
  const y = useNodesStore(
    (s) => s.nodeLookup.get(nodeKey)?.internals.positionAbsolute.y ?? 0,
  );
  const { ref, box: spot } = BasePrimitive.useCanvasBox<HTMLDivElement>(
    { x, y },
    layout,
  );
  // The text has no place to draw until the first measure.
  const shown = box.areaIsZero(spot) ? "" : name;
  const { width } = Value.use({
    aetherKey: `${nodeKey}-readout`,
    level: LEVEL,
    box: box.construct(xy.translateY(box.topLeft(spot), 1), {
      height: HEIGHT,
      width: shown == null ? INLINE_SIZE : box.width(spot),
    }),
    location: shown == null ? undefined : CENTER,
    telem:
      shown == null
        ? Value.stringSource({ channel, precision, notation })
        : telem.fixedString(shown),
    minWidth: INLINE_SIZE,
    notation,
    stalenessTimeout,
  });
  return (
    <div
      ref={ref}
      className={CSS.cls(CSS.BE("symbol", "readout"), className)}
      {...rest}
    >
      <Primitive.Box
        units={units}
        unitsLevel={UNITS_LEVEL}
        inlineSize={INLINE_SIZE}
        dimensions={{ width, height: HEIGHT }}
      />
    </div>
  );
};

export interface ReadoutProps extends ContentProps {
  config: schematic.ReadoutConfig;
  /** The orientation of the symbol, which the start side turns with. */
  orientation: location.Outer;
  onChange: (next: { readout: schematic.ReadoutConfig }) => void;
}

/**
 * Readout shows the state of a symbol in the box of a value. It starts on the side of
 * the body away from the actuator, which each drawing has at its top, and a person
 * drags it to another side. A drop on the start side clears the stored side, so the
 * readout turns with the symbol again.
 */
export const Readout = Grid.createItem<ReadoutProps>(
  ({ config, orientation, onChange, ...rest }) => {
    const start: location.Outer = Handle.smart("bottom", orientation);
    return (
      <Grid.Item
        itemKey="readout"
        location={config.orientation ?? start}
        onLocationChange={(loc) => {
          if (loc === "center") return;
          onChange({
            readout: { ...config, orientation: loc === start ? undefined : loc },
          });
        }}
      >
        <Internal {...rest} />
      </Grid.Item>
    );
  },
);
Readout.displayName = "Readout.GridItem";

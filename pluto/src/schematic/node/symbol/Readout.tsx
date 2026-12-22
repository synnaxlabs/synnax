// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { type bounds, location, type notation, type text } from "@synnaxlabs/x";
import { useNodesStore } from "@xyflow/react";
import type { ComponentPropsWithoutRef, ReactElement } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { Value } from "@/vis/value";

// The level that a new readout stores.
const LEVEL: text.Level = "h4";

interface NumberProps {
  /** The channel that the readout shows as a number when it has no name to show. */
  channel: channel.Key;
  units?: string;
  /** The range of the state, which sets the width of the box. */
  range?: bounds.Bounds;
  precision?: number;
  notation?: notation.Notation;
  /** Names what places the body in its node, such as its insets. */
  layout: string;
}

interface ContentProps extends NumberProps {
  nodeKey: string;
  /** The name of the state. Null shows the number on the channel. */
  name: string | null;
  /** The names of every state, which size the box. Undefined for a number state. */
  names?: string[];
}

interface InternalProps
  extends
    ContentProps,
    Omit<ComponentPropsWithoutRef<"div">, keyof ContentProps | "children"> {}

const Number = ({
  nodeKey,
  names,
  channel,
  precision,
  notation,
  layout,
  units,
  range,
  ...rest
}: Omit<InternalProps, "name">): ReactElement => {
  const x = useNodesStore(
    (s) => s.nodeLookup.get(nodeKey)?.internals.positionAbsolute.x ?? 0,
  );
  const y = useNodesStore(
    (s) => s.nodeLookup.get(nodeKey)?.internals.positionAbsolute.y ?? 0,
  );
  // The box is empty until the first measure, and a value draws nothing in it then.
  const { ref, box } = BasePrimitive.useCanvasBox<HTMLDivElement>({ x, y }, layout);
  const { width, groupWidth } = Value.use({
    aetherKey: `${nodeKey}-readout`,
    level: LEVEL,
    box,
    // A number with no names has units beside it. Another takes the place of a name.
    group: names == null ? { units, range } : undefined,
    location: location.CENTER,
    telem: Value.stringSource({ channel, precision, notation }),
    precision,
    notation,
    minWidth: 0,
    placeholder: Primitive.PLACEHOLDER,
  });
  return (
    <Primitive.Box
      {...rest}
      ref={ref}
      level={LEVEL}
      width={width}
      minWidth={groupWidth}
      units={units}
      names={names}
    />
  );
};

const Internal = ({ name, className, ...rest }: InternalProps): ReactElement => {
  const cls = CSS.cls(CSS.BE("symbol", "readout"), className);
  if (name == null) return <Number {...rest} className={cls} />;
  const { nodeKey, channel, units, range, precision, notation, layout, ...box } = rest;
  return (
    <Primitive.Box {...box} className={cls} level={LEVEL}>
      {name.length === 0 ? (
        <Primitive.Placeholder level={LEVEL} />
      ) : (
        <Text.Text level={LEVEL} variant="numeric">
          {name}
        </Text.Text>
      )}
    </Primitive.Box>
  );
};

export interface ReadoutProps extends ContentProps {
  config: schematic.ReadoutConfig;
  /** The orientation of the symbol, which the start side turns with. */
  orientation: location.Outer;
  onChange: (next: { readout: schematic.ReadoutConfig }) => void;
}

/**
 * Readout shows the state of a symbol in the box of a readout. It starts on the side of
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

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { type bounds, type color, location, type notation } from "@synnaxlabs/x";
import { useNodesStore } from "@xyflow/react";
import type { ComponentPropsWithoutRef, ReactElement } from "react";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { Lens } from "@/schematic/lens";
import { Grid } from "@/schematic/node/common/grid";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/common/readout/primitive";
import { telem } from "@/telem/aether";
import { Text as PText } from "@/text";
import type { text } from "@/text/aether";
import { Readout } from "@/vis/readout";
import { Value } from "@/vis/value";

const NUMBER_LOOK: text.Look = { size: 16, weight: 400 };
const NAME_LOOK: text.Look = { size: 16, weight: 500 };

interface NumberProps {
  /** The channel that the readout shows as a number when it has no name to show. */
  channel: channel.Key;
  rollingAverage?: number;
  stalenessTimeout?: number;
  units?: string;
  /** The range of the number, which sets the width of the box. */
  range?: bounds.Bounds;
  precision?: number;
  notation?: notation.Notation;
  /** The limits of the number, which show in a strip under it. */
  redline?: color.Scale;
  /** Called when the number goes past a limit, or comes back. */
  onOffNominalChange?: (offNominal: boolean) => void;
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
  rollingAverage,
  stalenessTimeout,
  precision,
  notation,
  redline,
  onOffNominalChange,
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
  const { layout: slot } = Grid.useSlot();
  const position = { x, y };
  const place = `${layout} ${slot}`;
  const { ref, box } = BasePrimitive.useCanvasBox<HTMLDivElement>(position, place);
  const faded = Lens.useFaded(nodeKey);
  const source = telem.streamChannelValue({ channel, rollingAverage, units });
  const { unit } = Readout.useUnit(channel, units);
  const {
    width,
    groupWidth,
    units: shown = unit,
  } = Value.use({
    faded,
    aetherKey: `${nodeKey}-readout`,
    look: NUMBER_LOOK,
    box,
    // A number with no names has units beside it. Another takes the place of a name.
    group: names == null ? { units: unit, range } : undefined,
    location: location.CENTER,
    telem: source,
    precision,
    notation,
    stalenessTimeout,
    minWidth: 0,
    placeholder: Readout.PLACEHOLDER,
  });
  // The canvas measures the default width after the box mounts.
  Keepout.useRefit(nodeKey, groupWidth == null ? null : true);
  return (
    <Primitive.Box
      {...rest}
      readingRef={ref}
      look={NAME_LOOK}
      width={width}
      minWidth={groupWidth}
      units={names == null ? shown : undefined}
      names={names}
      strip={
        redline != null && redline.bands.length > 0 ? (
          <Primitive.Strip
            aetherKey={`${nodeKey}-strip`}
            position={position}
            layout={place}
            faded={faded}
            source={source}
            scale={redline}
            stalenessTimeout={stalenessTimeout}
            onOffNominalChange={onOffNominalChange}
          />
        ) : undefined
      }
    />
  );
};

const Internal = ({ name, className, ...rest }: InternalProps): ReactElement => {
  Keepout.useRefit(rest.nodeKey, rest.names?.join("\n"));
  const pageProps = PText.usePageProps(NAME_LOOK);
  const cls = CSS.cls(CSS.BE("symbol", "readout"), className);
  if (name == null) return <Number {...rest} className={cls} />;
  const {
    nodeKey,
    channel,
    rollingAverage,
    stalenessTimeout,
    units,
    range,
    precision,
    notation,
    redline,
    onOffNominalChange,
    layout,
    ...box
  } = rest;
  return (
    <Primitive.Box {...box} className={cls} look={NAME_LOOK}>
      {name.length === 0 ? (
        <Readout.Placeholder look={NAME_LOOK} />
      ) : (
        <Text.Text {...pageProps} variant="numeric">
          {name}
        </Text.Text>
      )}
    </Primitive.Box>
  );
};

export interface ItemProps extends ContentProps {
  /** start is the side of the screen that the readout sits on until a person moves
   * it. */
  start: location.Location;
}

/** Item shows the value of a symbol in the box of a readout, as an item of its grid. */
export const Item = Grid.createItem<ItemProps>(({ start, ...rest }) => (
  <Grid.Item itemKey="readout" location={start}>
    <Internal {...rest} />
  </Grid.Item>
));
Item.displayName = "Readout.Item";

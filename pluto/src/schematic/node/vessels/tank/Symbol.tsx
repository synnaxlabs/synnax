// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { border, box, primitive, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Border } from "@/schematic/node/common/border";
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Scale } from "@/schematic/node/common/scale";
import type { NodeProps } from "@/schematic/node/spec";
import { Tank } from "@/schematic/node/vessels/tank/Primitive";
import { floor } from "@/schematic/node/vessels/tank/supports";
import { corners, level } from "@/schematic/node/vessels/tank/wall";
import { Scale as VisScale } from "@/vis/scale";

// The wall draws at the default width, because the tank sets none.
const STROKE_WIDTH = Border.DEFAULT_STROKE_WIDTH;
// The canvas fill and the DOM wall round to device pixels independently, so the fill is
// aimed at the middle of the stroke. Half the stroke absorbs the difference.
const OVERLAP = STROKE_WIDTH / 2;
// React Flow stops a resize at a 10 px box, which holds a tank with no supports. A tank
// on supports stops at the same height.
const MIN_HEIGHT = 10;

interface BodyProps extends NodeProps<schematic.TankNodeConfig> {
  staleIndicated: boolean;
}

const Body = ({
  nodeKey,
  onConfigChange,
  selected,
  config,
  staleIndicated,
}: BodyProps): ReactElement => {
  const resolve = Color.useResolve();
  const {
    label,
    fillColor,
    strokeColor,
    dimensions = Border.DEFAULT_DIMENSIONS,
    borderRadius,
    ends,
    shape,
    heads,
    supports,
  } = config;
  const deleted = Channel.useDeleted(config.channel);
  // The node's box holds the supports below the tank, which keep their height.
  const below = floor(shape, supports);
  return (
    <Grid.Grid
      allowCenter
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
      keepAspectRatio={shape === "sphere"}
      onResize={({ width, height }) =>
        onConfigChange({
          dimensions: { width, height: Math.max(height - below, MIN_HEIGHT) },
        })
      }
    >
      <Label.Label config={label} onChange={onConfigChange} />
      <Indicator.Slot stale={staleIndicated} />
      {deleted && <Deleted.Item />}
      <Tank
        strokeColor={resolve(strokeColor)}
        dimensions={dimensions}
        borderRadius={borderRadius}
        fillColor={resolve(fillColor)}
        ends={ends}
        shape={shape}
        heads={heads}
        supports={supports}
      />
    </Grid.Grid>
  );
};

// Filled draws the level of the tank's channel and reports when it goes stale.
const Filled = (props: NodeProps<schematic.TankNodeConfig>): ReactElement => {
  const { nodeKey, position, config } = props;
  const {
    channel,
    rollingAverage,
    borderRadius = Border.DEFAULT_RADIUS,
    shape,
    heads,
    caretVisible,
    scaleVisible,
    dimensions: dims = Border.DEFAULT_DIMENSIONS,
  } = config;
  const telem = Scale.source({ channel, rollingAverage });
  const vis = Scale.useVisProps({
    ...config,
    caretHidden: !caretVisible,
    scaleHidden: !scaleVisible,
  });
  const { stale } = VisScale.use({
    ...vis,
    telem,
    aetherKey: nodeKey,
    box: box.construct(xy.translate(position ?? xy.ZERO, OVERLAP), {
      width: dims.width - OVERLAP * 2,
      height: dims.height - OVERLAP * 2,
    }),
    direction: "y",
    externalScale: true,
    showSurface: true,
    outline: level(
      corners(dims, {
        shape,
        heads,
        borderRadius: border.constructRadius(borderRadius),
      }),
      dims,
      STROKE_WIDTH,
    ),
  });
  return <Body {...props} staleIndicated={stale} />;
};

export const Symbol = (props: NodeProps<schematic.TankNodeConfig>): ReactElement =>
  primitive.isNonZero(props.config.channel) ? (
    <Filled {...props} />
  ) : (
    <Body {...props} staleIndicated={false} />
  );

/** Renders the tank in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  strokeColor,
  fillColor,
  dimensions: _dimensions,
  ...rest
}: schematic.TankNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Tank {...rest} strokeColor={resolve(strokeColor)} fillColor={resolve(fillColor)} />
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { border, box, type dimensions, primitive, xy } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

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
import { vesselBox } from "@/schematic/node/vessels/tank/shape";
import { floor } from "@/schematic/node/vessels/tank/supports";
import { corners, level } from "@/schematic/node/vessels/tank/wall";
import { Scale as VisScale } from "@/vis/scale";

// The wall draws at the default width, because the tank sets none.
const STROKE_WIDTH = Border.DEFAULT_STROKE_WIDTH;
// The canvas fill and the DOM wall round to device pixels independently, so the fill is
// aimed at the middle of the stroke. Half the stroke absorbs the difference.
const OVERLAP = STROKE_WIDTH / 2;
// The least height of a tank. A resize stops the node's box at it plus the supports, so
// the bottom of a tank on supports stays put.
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
    nozzles,
  } = config;
  const deleted = Channel.useDeleted(config.channel);
  // The node's box holds the supports below the tank, which keep their height.
  const below = floor(shape, supports);
  const start = useRef({ box: dimensions, tank: dimensions });
  return (
    <Grid.Grid
      allowCenter
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
      keepAspectRatio={shape === "sphere"}
      minHeight={MIN_HEIGHT + below}
      foot={below}
      onResizeStart={(from) => {
        start.current = { box: from, tank: dimensions };
      }}
      onResize={({ width, height }) => {
        // A drag that keeps the aspect keeps the aspect of the node's box, supports
        // included, so the tank keeps its own aspect and its supports their height.
        const { box: from, tank } = start.current;
        const kept = width !== from.width && height !== from.height;
        const next = {
          width,
          height: kept
            ? Math.round((width * tank.height) / tank.width)
            : height - below,
        };
        onConfigChange({ dimensions: next });
        return { width, height: next.height + below };
      }}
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
        nozzles={nozzles}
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

/**
 * previewBox returns the box a preview draws a tank in: the default box, turned for its
 * shape, and as wide as it is tall for a sphere. Each shape then draws its wall at one
 * weight in a thumbnail.
 */
const previewBox = (shape?: schematic.VesselShape): dimensions.Dimensions => {
  const { width, height } = Border.DEFAULT_DIMENSIONS;
  const side = Math.max(width, height);
  if (shape === "sphere") return { width: side, height: side };
  return vesselBox(Border.DEFAULT_DIMENSIONS, "vertical", shape);
};

/**
 * Renders the tank in the symbol list and in a thumbnail, with its colors resolved for
 * the theme.
 */
export const Preview = ({
  strokeColor,
  fillColor,
  dimensions: _dimensions,
  ...rest
}: schematic.TankNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Tank
      {...rest}
      preview
      dimensions={previewBox(rest.shape)}
      strokeColor={resolve(strokeColor)}
      fillColor={resolve(fillColor)}
    />
  );
};

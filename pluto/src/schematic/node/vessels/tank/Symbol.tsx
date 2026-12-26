// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, type dimensions, primitive, xy } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { useHasCoil } from "@/schematic/assembly/coilHosts";
import { COIL_MIN_HEIGHT, fitCoil } from "@/schematic/assembly/geometry";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { Border } from "@/schematic/node/common/border";
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Scale } from "@/schematic/node/common/scale";
import type { NodeProps } from "@/schematic/node/spec";
import {
  Drawing,
  type Geometry,
  Tank,
  useGeometry,
} from "@/schematic/node/vessels/tank/Primitive";
import { vesselBox } from "@/schematic/node/vessels/tank/shape";
import { floor } from "@/schematic/node/vessels/tank/supports";
import { contents, level } from "@/schematic/node/vessels/tank/wall";
import { Tube } from "@/schematic/tube";
import { telem } from "@/telem/aether";
import { Scale as VisScale } from "@/vis/scale";

// The canvas fill and the DOM wall round to device pixels independently, so the fill is
// aimed at the middle of the stroke. Half the stroke absorbs the difference.
const OVERLAP = Tube.WALL / 2;
// The least height of a tank. A resize stops the node's box at it plus the supports, so
// the bottom of a tank on supports stays put.
const MIN_HEIGHT = 10;

interface VesselProps extends NodeProps<schematic.TankNodeConfig> {
  geometry: Geometry;
}
interface BodyProps extends VesselProps {
  live?: boolean;
  staleIndicated: boolean;
  /** Whether a sample of the level has arrived. */
  received: boolean;
}

const Body = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config,
  staleIndicated,
  received,
  geometry,
  live,
}: BodyProps): ReactElement => {
  const resolve = Color.useResolve();
  const {
    label,
    places,
    fillColor,
    strokeColor,
    dimensions = Border.DEFAULT_DIMENSIONS,
    shape,
    supports,
  } = config;
  const deleted = Channel.useDeleted(config.channel);
  Lens.useReport(nodeKey, {
    lost: Lens.isLost({
      channel: config.channel,
      stale: staleIndicated,
      received,
      deleted,
    }),
  });
  const showsLevel = live === true && !deleted;
  // The node's box holds the supports below the tank, which keep their height.
  const hasCoil = useHasCoil(nodeKey);
  const below = floor(shape, supports);
  const start = useRef({ box: dimensions, tank: dimensions });
  return (
    <Grid.Grid
      allowCenter
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
      places={places}
      onPlacesChange={onConfigChange}
      resizeHandles={config.jacketCoverage == null ? undefined : []}
      keepAspectRatio={shape === "sphere"}
      minHeight={(hasCoil ? COIL_MIN_HEIGHT : MIN_HEIGHT) + below}
      foot={below}
      onResizeStart={(from) => {
        start.current = { box: from, tank: dimensions };
      }}
      resizeValue={dimensions}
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
        const size = hasCoil ? fitCoil(next, shape) : next;
        onConfigChange({ dimensions: size });
        return { width: size.width, height: size.height + below };
      }}
    >
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
      <Indicator.Corner stale={staleIndicated} />
      {deleted && <Deleted.Item />}
      <Drawing
        strokeColor={resolve(strokeColor)}
        // The canvas paints the fill under a live level, which the DOM would cover.
        fillColor={showsLevel ? undefined : resolve(fillColor)}
        geometry={geometry}
        live={showsLevel}
        tint={fillColor == null && !showsLevel ? Flow.TINT.rest : undefined}
      />
    </Grid.Grid>
  );
};

// Filled draws the level of the tank's channel and reports when it goes stale.
const Filled = (props: VesselProps): ReactElement => {
  const { nodeKey, position, config } = props;
  const {
    channel,
    rollingAverage,
    caretVisible,
    scaleVisible,
    dimensions: dims = Border.DEFAULT_DIMENSIONS,
  } = config;
  const vis = Scale.useVisProps({
    ...config,
    caretHidden: !caretVisible,
    scaleHidden: !scaleVisible,
  });
  const t = Theming.use();
  const resolve = Color.useResolve();
  // An unset fill or level color is Auto: the medium in the color the wall draws in,
  // mixed over the ground so the canvas paints it opaque.
  const wall = theme.legible(resolve(config.strokeColor) ?? t.colors.gray.l11, t);
  const ground = t.colors.gray.l0;
  const autoLevel = config.levelColor == null;
  const { outer, covers, coverPath } = props.geometry;
  const origin = position ?? xy.ZERO;
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = VisScale.use({
    faded,
    ...vis,
    color: autoLevel ? color.over(wall, ground, Flow.TINT.level) : vis.color,
    surfaceColor: autoLevel ? color.setOpacity(wall, 1) : undefined,
    backgroundColor:
      config.fillColor == null
        ? color.over(wall, ground, Flow.TINT.rest)
        : resolve(config.fillColor),
    telem: telem.streamChannelValue({ channel, rollingAverage }),
    aetherKey: nodeKey,
    box: box.construct(xy.translate(position ?? xy.ZERO, OVERLAP), {
      width: dims.width - OVERLAP * 2,
      height: dims.height - OVERLAP * 2,
    }),
    direction: "y",
    externalScale: true,
    showSurface: true,
    outline:
      covers.length === 0
        ? level(outer, dims, Tube.WALL)
        : contents(outer, dims, Tube.WALL) + coverPath,
    extent:
      covers.length === 0
        ? undefined
        : {
            origin,
            box: box.translate(
              box.bound([box.construct(xy.ZERO, dims), ...covers.map((c) => c.box)]),
              origin,
            ),
          },
  });
  return (
    <Body {...props} live={vis.showFill} staleIndicated={stale} received={received} />
  );
};

export const Symbol = (props: NodeProps<schematic.TankNodeConfig>): ReactElement => {
  const geometry = useGeometry(props.config);
  return primitive.isNonZero(props.config.channel) ? (
    <Filled {...props} geometry={geometry} />
  ) : (
    <Body {...props} geometry={geometry} staleIndicated={false} received={false} />
  );
};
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
      tint={fillColor == null ? Flow.TINT.rest : undefined}
    />
  );
};

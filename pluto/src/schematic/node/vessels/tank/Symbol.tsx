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
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { Border } from "@/schematic/node/common/border";
import { Scale } from "@/schematic/node/common/scale";
import { Shell } from "@/schematic/node/common/shell";
import type { NodeProps } from "@/schematic/node/spec";
import { Coil } from "@/schematic/node/vessels/coil";
import { autoLevelColor } from "@/schematic/node/vessels/tank/level";
import {
  Drawing,
  type Geometry,
  useGeometry,
} from "@/schematic/node/vessels/tank/Primitive";
import { vesselBox } from "@/schematic/node/vessels/tank/shape";
import { floor } from "@/schematic/node/vessels/tank/supports";
import { contents, level } from "@/schematic/node/vessels/tank/wall";
import { Tube } from "@/schematic/tube";
import { telem } from "@/telem/aether";
import { Readout } from "@/vis/readout";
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

const Body = (props: BodyProps): ReactElement => {
  const { nodeKey, onConfigChange, config, staleIndicated, received, geometry, live } =
    props;
  const resolve = Color.useResolve();
  const {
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
  const hasCoil = Coil.useIsHost(nodeKey);
  const below = floor(shape, supports);
  const start = useRef({ box: dimensions, tank: dimensions });
  return (
    <Shell.Shell
      {...props}
      grid={{
        allowCenter: true,
        allowRotate: false,
        resizeHandles: config.jacketCoverage == null ? undefined : [],
        keepAspectRatio: shape === "sphere",
        minHeight: (hasCoil ? Coil.MIN_TANK_HEIGHT : MIN_HEIGHT) + below,
        foot: below,
        onResizeStart: (from) => {
          start.current = { box: from, tank: dimensions };
        },
        resizeValue: dimensions,
        onResize: ({ width, height }) => {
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
          const size = hasCoil ? Coil.growTank(next, shape) : next;
          onConfigChange({ dimensions: size });
          return { width: size.width, height: size.height + below };
        },
      }}
      stale={staleIndicated ? [config.channel] : []}
      missing={received ? [] : [config.channel]}
      deleted={deleted ? [config.channel] : []}
    >
      <Drawing
        strokeColor={resolve(strokeColor)}
        // The canvas paints the fill under a live level, which the DOM would cover.
        fillColor={showsLevel ? undefined : resolve(fillColor)}
        geometry={geometry}
        live={showsLevel}
        tint={fillColor == null && !showsLevel ? Flow.TINT.rest : undefined}
      />
    </Shell.Shell>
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
    units,
    dimensions: dims = Border.DEFAULT_DIMENSIONS,
  } = config;
  const vis = Scale.useVisProps({
    ...config,
    caretHidden: !caretVisible,
    scaleHidden: !scaleVisible,
  });
  const t = Theming.use();
  const resolve = Color.useResolve();
  const stroke = resolve(config.strokeColor);
  // An unset fill or level color is Auto: the medium in the color the wall draws in,
  // mixed over the ground so the canvas paints it opaque.
  const wall = theme.symbolColor(t, stroke);
  const ground = t.colors.gray.l0;
  const autoLevel = config.levelColor == null;
  const { outer, covers, coverPath } = props.geometry;
  const origin = position ?? xy.ZERO;
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = VisScale.use({
    faded,
    ...vis,
    units: Readout.useUnit(channel, units).unit,
    color: autoLevel ? autoLevelColor(t, stroke) : vis.color,
    surfaceColor: autoLevel ? color.setOpacity(wall, 1) : undefined,
    backgroundColor:
      config.fillColor == null
        ? color.over(wall, ground, Flow.TINT.rest)
        : resolve(config.fillColor),
    telem: telem.streamChannelValue({ channel, rollingAverage, units }),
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
  const geometry = useGeometry({ ...rest, dimensions: previewBox(rest.shape) });
  return (
    <Drawing
      preview
      geometry={geometry}
      strokeColor={resolve(strokeColor)}
      fillColor={resolve(fillColor)}
      tint={fillColor == null ? Flow.TINT.rest : undefined}
    />
  );
};

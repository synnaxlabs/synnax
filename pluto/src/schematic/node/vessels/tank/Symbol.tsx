// Copyright 2027 Synnax Labs, Inc.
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
import { type PropsWithChildren, type ReactElement, useRef, useState } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { Border } from "@/schematic/node/common/border";
import type { Places } from "@/schematic/node/common/places";
import { Readout } from "@/schematic/node/common/readout";
import { Shell } from "@/schematic/node/common/shell";
import type { NodeProps } from "@/schematic/node/spec";
import { Accessories } from "@/schematic/node/vessels/accessories";
import { Coil } from "@/schematic/node/vessels/coil";
import {
  INSIDE,
  numberStart,
  showsNumber,
  showsScale,
} from "@/schematic/node/vessels/tank/display";
import { isJacket } from "@/schematic/node/vessels/tank/jacket";
import { autoLevelColor } from "@/schematic/node/vessels/tank/level";
import {
  Drawing,
  type Geometry,
  useGeometry,
} from "@/schematic/node/vessels/tank/Primitive";
import { type Measured, roomOf, Scale } from "@/schematic/node/vessels/tank/Scale";
import { vesselBox } from "@/schematic/node/vessels/tank/shape";
import { floor } from "@/schematic/node/vessels/tank/supports";
import { contents, level } from "@/schematic/node/vessels/tank/wall";
import { Tube } from "@/schematic/tube";
import { telem } from "@/telem/aether";
import { Level } from "@/vis/level";
import type { Problem } from "@/vis/problem";

// The canvas fill and the DOM wall round to device pixels independently, so the fill is
// aimed at the middle of the stroke. Half the stroke absorbs the difference.
const OVERLAP = Tube.WALL / 2;
// The least height of a tank. A resize stops the node's box at it plus the supports, so
// the bottom of a tank on supports stays put.
const MIN_HEIGHT = 10;

interface VesselProps extends NodeProps<schematic.TankNodeConfig> {
  geometry: Geometry;
}

interface BodyProps extends VesselProps, Partial<Problem.Lost> {
  /** live is true while the canvas paints the level. */
  live?: boolean;
  /** scale is the room of the scale beside the tank. */
  scale?: Places.Scale;
}

const Body = ({
  live = false,
  scale,
  children,
  ...props
}: PropsWithChildren<BodyProps>): ReactElement => {
  const { nodeKey, onConfigChange, config, geometry } = props;
  const { fillColor, strokeColor, dimensions, shape, supports } = config;
  const [stroke, fill] = Color.useValues([strokeColor, fillColor]);
  // The node's box holds the supports below the tank, which keep their height.
  const hasCoil = Accessories.useHasCoil(nodeKey);
  const below = floor(shape, supports);
  const start = useRef({ box: dimensions, tank: dimensions });
  return (
    <Shell.Shell
      {...props}
      grid={{
        inside: INSIDE,
        allowRotate: false,
        resizeHandles: isJacket(config) ? [] : undefined,
        keepAspectRatio: shape === "sphere",
        minHeight: (hasCoil ? Coil.MIN_TANK_HEIGHT : MIN_HEIGHT) + below,
        foot: below,
        scale,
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
    >
      {children}
      <Drawing
        strokeColor={stroke}
        // The canvas paints the fill under a live level, which the DOM would cover.
        fillColor={live ? undefined : fill}
        geometry={geometry}
        live={live}
        tint={fillColor == null && !live ? Flow.TINT.rest : undefined}
      />
    </Shell.Shell>
  );
};

// Filled draws the level of the tank's channel, its scale, and its number.
const Filled = (props: VesselProps): ReactElement => {
  const { nodeKey, position = xy.ZERO, config, geometry } = props;
  const {
    channel,
    rollingAverage,
    units,
    bounds,
    precision,
    notation,
    stalenessTimeout,
    redline,
    targetChannel,
    levelHidden,
    scaleSide,
    dimensions: dims,
  } = config;
  const t = Theming.use();
  const [stroke, fill, levelColor] = Color.useValues([
    config.strokeColor,
    config.fillColor,
    config.levelColor,
  ]);
  // An unset fill or level color is Auto: the medium in the color the wall draws in,
  // mixed over the ground so the canvas paints it opaque.
  const wall = theme.symbolColor(t, stroke);
  const ground = t.colors.gray.l0;
  const autoLevel = config.levelColor == null;
  const { outer, covers, coverPath, below } = geometry;
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = Level.use({
    aetherKey: nodeKey,
    faded,
    hidden: levelHidden,
    bounds,
    stalenessTimeout,
    color: autoLevel ? autoLevelColor(t, stroke) : levelColor,
    surfaceColor: autoLevel ? color.setOpacity(wall, 1) : undefined,
    backgroundColor:
      config.fillColor == null ? color.over(wall, ground, Flow.TINT.rest) : fill,
    telem: telem.streamChannelValue({ channel, rollingAverage, units }),
    box: box.construct(xy.translate(position, OVERLAP), {
      width: dims.width - OVERLAP * 2,
      height: dims.height - OVERLAP * 2,
    }),
    outline:
      covers.length === 0
        ? level(outer, dims, Tube.WALL)
        : contents(outer, dims, Tube.WALL) + coverPath,
    extent:
      covers.length === 0
        ? undefined
        : {
            origin: position,
            box: box.translate(
              box.bound([box.construct(xy.ZERO, dims), ...covers.map((c) => c.box)]),
              position,
            ),
          },
  });
  const scaled = showsScale(config);
  const numbered = showsNumber(config);
  const jacketed = Accessories.useHasJacket(nodeKey);
  const [measured, setMeasured] = useState<Measured>({
    numberWidth: 0,
    offNominal: false,
  });
  const [pastStrip, setPastStrip] = useState(false);
  const scale = scaled ? roomOf(scaleSide, measured.numberWidth, jacketed) : undefined;
  // The bar of the scale shows the limits. With no scale, a strip under the number
  // does.
  const stripped = numbered && !scaled && redline.bands.length > 0;
  const deleted = Channel.useDeleted(channel);
  const targetDeleted = Channel.useDeleted(targetChannel) && scaled;
  Lens.useReport(nodeKey, {
    reading: scaled || numbered,
    offNominal: (scaled && measured.offNominal) || (stripped && pastStrip),
    lost: Lens.isLost({ channel, stale, received, deleted }),
  });
  return (
    <Body
      {...props}
      live={!levelHidden && !deleted}
      scale={scale}
      stale={stale ? [channel] : []}
      missing={received ? [] : [channel]}
      deleted={[
        ...(deleted ? [channel] : []),
        ...(targetDeleted ? [targetChannel] : []),
      ]}
    >
      {numbered && (
        <Readout.Item
          nodeKey={nodeKey}
          start={numberStart(config)}
          name={null}
          channel={channel}
          rollingAverage={rollingAverage}
          stalenessTimeout={stalenessTimeout}
          units={units}
          range={bounds}
          precision={precision}
          notation={notation}
          redline={stripped ? redline : undefined}
          onOffNominalChange={setPastStrip}
          layout={`${dims.width} ${dims.height} ${below} ${scale?.gap} ${scale?.width}`}
        />
      )}
      {scale != null && (
        <Scale
          nodeKey={nodeKey}
          position={position}
          config={config}
          geometry={geometry}
          inset={OVERLAP}
          gap={scale.gap}
          onMeasure={setMeasured}
        />
      )}
    </Body>
  );
};

// Empty draws a tank that reads no channel.
const Empty = (props: VesselProps): ReactElement => {
  Lens.useReport(props.nodeKey, {});
  return <Body {...props} />;
};

export const Symbol = (props: NodeProps<schematic.TankNodeConfig>): ReactElement => {
  const geometry = useGeometry(props.config);
  const Vessel = primitive.isNonZero(props.config.channel) ? Filled : Empty;
  return <Vessel {...props} geometry={geometry} />;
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
  const [stroke, fill] = Color.useValues([strokeColor, fillColor]);
  const geometry = useGeometry({ ...rest, dimensions: previewBox(rest.shape) });
  return (
    <Drawing
      preview
      geometry={geometry}
      strokeColor={stroke}
      fillColor={fill}
      tint={fillColor == null ? Flow.TINT.rest : undefined}
    />
  );
};

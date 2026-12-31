// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/primitive/primitive.css";

import type { schematic } from "@synnaxlabs/client";
import { box, dimensions, location, primitive, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Scale as BaseScale } from "@/schematic/node/common/scale";
import { Shell } from "@/schematic/node/common/shell";
import { Scale } from "@/schematic/node/general/scale/Primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { Readout } from "@/vis/readout";
import { Scale as VisScale } from "@/vis/scale";

export const Symbol = (props: NodeProps<schematic.ScaleNodeConfig>): ReactElement => {
  const { nodeKey, position, onConfigChange, config } = props;
  const { dimensions: dims, orientation, channel, rollingAverage, units } = config;
  const dir = location.direction(orientation);
  // The configured dimensions are the bar's own. The ticks live beside it, so the
  // symbol takes the gutter on top of them.
  const vis = BaseScale.useVisProps(config);
  const gutter = VisScale.gutter(vis);
  const outer: dimensions.Dimensions =
    dir === "y"
      ? { width: dims.width + gutter, height: dims.height }
      : { width: dims.width, height: dims.height + gutter };
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = VisScale.use({
    faded,
    ...vis,
    units: Readout.useUnit(channel, units).unit,
    telem: telem.streamChannelValue({ channel, rollingAverage, units }),
    aetherKey: nodeKey,
    box: box.construct(position ?? xy.ZERO, outer),
    direction: dir,
  });
  const deleted = Channel.useDeleted(channel);
  Lens.useReport(nodeKey, {
    reading: true,
    lost: Lens.isLost({ channel, stale, received, deleted }),
  });
  // The bar has one orientation per axis, so rotating it toggles between them.
  const handleRotate = (): void =>
    onConfigChange({
      orientation: dir === "y" ? "right" : "top",
      dimensions: dimensions.swap(dims),
      side: location.swapAxis(config.side),
      caretSide: location.swapAxis(config.caretSide),
    });
  const handleResize = ({ width, height }: dimensions.Dimensions): void =>
    onConfigChange({
      dimensions:
        dir === "y"
          ? { width: Math.max(0, width - gutter), height }
          : { width, height: Math.max(0, height - gutter) },
    });
  return (
    <Shell.Shell
      {...props}
      grid={{
        orientation,
        onRotate: handleRotate,
        resizeValue: dims,
        onResize: handleResize,
      }}
      stale={stale ? [channel] : []}
      missing={received ? [] : [channel]}
      deleted={deleted ? [channel] : []}
      unset={primitive.isZero(channel)}
    >
      <div style={outer} className={CSS.B("symbol-primitive")} />
    </Shell.Shell>
  );
};

/**
 * Renders the scale in the symbol list and in a thumbnail, with its colors resolved
 * for the theme.
 */
export const Preview = ({
  levelColor,
  axisColor,
  ...rest
}: schematic.ScaleNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Scale {...rest} levelColor={resolve(levelColor)} axisColor={resolve(axisColor)} />
  );
};

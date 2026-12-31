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
import { box, dimensions, primitive, type text, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Shell } from "@/schematic/node/common/shell";
import { Gauge } from "@/schematic/node/general/gauge/Primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { Gauge as BaseGauge } from "@/vis/gauge";
import { Readout } from "@/vis/readout";

const GAUGE_DIMENSIONS: Record<text.Level, dimensions.Dimensions> = {
  h1: dimensions.construct(220),
  h2: dimensions.construct(190),
  h3: dimensions.construct(160),
  h4: dimensions.construct(130),
  h5: dimensions.construct(100),
  p: dimensions.construct(85),
  small: dimensions.construct(80),
  tiny: dimensions.construct(75),
};

const DEFAULT_DIMENSIONS = dimensions.construct(100);

export const Symbol = (props: NodeProps<schematic.GaugeNodeConfig>): ReactElement => {
  const {
    nodeKey,
    position,
    config: {
      level,
      strokeColor,
      channel,
      rollingAverage,
      precision,
      units,
      notation,
      bounds,
      barWidth,
      stalenessTimeout,
    },
  } = props;
  const resolve = Color.useResolve();
  const dims = GAUGE_DIMENSIONS[level] ?? DEFAULT_DIMENSIONS;
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = BaseGauge.use({
    faded,
    aetherKey: nodeKey,
    box: box.construct(position ?? xy.ZERO, dims),
    telem: telem.streamChannelValue({ channel, rollingAverage, units }),
    color: resolve(strokeColor),
    level,
    units: Readout.useUnit(channel, units).unit,
    bounds,
    precision,
    notation,
    barWidth,
    stalenessTimeout,
  });
  const deleted = Channel.useDeleted(channel);
  Lens.useReport(nodeKey, {
    reading: true,
    lost: Lens.isLost({ channel, stale, received, deleted }),
  });
  return (
    <Shell.Shell
      {...props}
      grid={{ allowRotate: false }}
      stale={stale ? [channel] : []}
      missing={received ? [] : [channel]}
      deleted={deleted ? [channel] : []}
      unset={primitive.isZero(channel)}
    >
      <div style={dims} className={CSS.B("symbol-primitive")} />
    </Shell.Shell>
  );
};

/** Renders the gauge in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  strokeColor,
  ...rest
}: schematic.GaugeNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return <Gauge {...rest} strokeColor={resolve(strokeColor)} />;
};

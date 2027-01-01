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
import { primitive, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Shell } from "@/schematic/node/common/shell";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { Gauge as Base } from "@/vis/gauge";
import { Readout } from "@/vis/readout";

/** The fields that a gauge and a scale share. */
export type Config = Omit<schematic.GaugeSymbolConfig, "shape" | "scaleVisible">;

export interface GaugeProps
  extends NodeProps<Config>, Pick<Base.UseProps, "track" | "numbered"> {
  /** How the body turns and resizes. */
  grid?: Shell.ShellProps["grid"];
}

/** Gauge is a symbol whose body is one value on a track, with its label and badges. */
export const Gauge = ({ track, numbered, grid, ...rest }: GaugeProps): ReactElement => {
  const {
    nodeKey,
    position = xy.ZERO,
    config: {
      channel,
      rollingAverage,
      precision,
      notation,
      units,
      stalenessTimeout,
      bounds,
      redline,
      targetChannel,
      barColor,
      barWidth,
      limitsWidth,
      size,
    },
  } = rest;
  const [color] = Color.useValues([barColor]);
  const { unit } = Readout.useUnit(channel, units);
  const layout = {
    track,
    size,
    numbered,
    scale: redline,
    color,
    barWidth,
    limitsWidth,
  };
  const { stale, received, offNominal } = Base.use({
    ...layout,
    aetherKey: nodeKey,
    position,
    faded: Lens.useFaded(nodeKey),
    telem: telem.streamChannelValue({ channel, rollingAverage, units }),
    target: primitive.isZero(targetChannel)
      ? undefined
      : telem.streamChannelValue({ channel: targetChannel, units: unit }),
    bounds,
    units: unit,
    precision,
    notation,
    stalenessTimeout,
  });
  const deleted = Channel.useDeleted(channel);
  const targetDeleted = Channel.useDeleted(targetChannel);
  Lens.useReport(nodeKey, {
    reading: true,
    offNominal,
    lost: Lens.isLost({ channel, stale, received, deleted }),
  });
  const { width, height } = Base.dimensionsOf(layout);
  return (
    <Shell.Shell
      {...rest}
      grid={grid}
      stale={stale ? [channel] : []}
      missing={received ? [] : [channel]}
      deleted={[
        ...(deleted ? [channel] : []),
        ...(targetDeleted ? [targetChannel] : []),
      ]}
      unset={primitive.isZero(channel)}
    >
      <div style={{ width, height }} className={CSS.B("symbol-primitive")} />
    </Shell.Shell>
  );
};

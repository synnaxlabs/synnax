// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { Value } from "@/vis/value";

const BACKGROUND_OVERSCAN = xy.construct(1, -4);
const BACKGROUND_SHIFT = xy.construct(2, 2);

/** Number draws the latest sample of a numeric channel on the canvas. */
export const Number = ({
  loading,
  unreadable,
  position = xy.ZERO,
  ...rest
}: KindProps): ReactElement => {
  const {
    nodeKey,
    config: {
      channel,
      rollingAverage,
      precision,
      notation,
      redline,
      stalenessTimeout,
      level,
      textColor,
      strokeColor,
      fillColor,
      inlineSize,
      units,
    },
  } = rest;
  const resolve = Color.useResolve();
  const telem = Value.stringSource({ channel, rollingAverage, precision, notation });
  const { width, stale } = Value.use({
    aetherKey: nodeKey,
    color: resolve(textColor),
    level,
    // A value draws nothing in an empty box.
    box: loading ? box.ZERO : Primitive.numberBox(position, level, inlineSize),
    telem,
    backgroundTelem: Value.backgroundTelem(telem, redline, resolve(fillColor)),
    minWidth: inlineSize,
    stalenessTimeout,
    notation,
    useWidthForBackground: true,
    valueBackgroundOverScan: BACKGROUND_OVERSCAN,
    valueBackgroundShift: BACKGROUND_SHIFT,
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      unknown={unreadable}
      width={width}
      units={units}
      strokeColor={resolve(strokeColor)}
    />
  );
};

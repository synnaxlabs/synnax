// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming } from "@synnaxlabs/lyra/theming";
import { box, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { Value } from "@/vis/value";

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
  const radius = Primitive.contentRadius(Theming.use());
  // The background fills the content, whose right corners meet the units.
  const borderRadius =
    units.length === 0
      ? radius
      : { topLeft: radius, bottomLeft: radius, topRight: 0, bottomRight: 0 };
  const { ref, box: content } = BasePrimitive.useCanvasBox<HTMLDivElement>(position);
  // The text starts at the left of the node, and the fill covers the content. Both are
  // empty until the first measure, and a value draws nothing in an empty box.
  const textBox = box.construct(
    { x: position.x, y: box.top(content) },
    { width: inlineSize, height: box.height(content) },
  );
  const telem = Value.stringSource({ channel, rollingAverage, precision, notation });
  const { width, stale } = Value.use({
    aetherKey: nodeKey,
    color: resolve(textColor),
    level,
    box: loading ? box.ZERO : textBox,
    telem,
    backgroundTelem: Value.backgroundTelem(
      Value.numberSource({ channel, rollingAverage }),
      redline,
      resolve(fillColor),
    ),
    minWidth: inlineSize,
    stalenessTimeout,
    notation,
    useWidthForBackground: true,
    valueBackgroundShift: xy.construct(box.left(content) - position.x, 0),
    borderRadius,
    placeholder: Primitive.PLACEHOLDER,
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      unknown={unreadable}
      width={width}
      units={units}
      strokeColor={resolve(strokeColor)}
    >
      <div ref={ref} className={CSS.BE("readout", "number")} />
    </Frame>
  );
};

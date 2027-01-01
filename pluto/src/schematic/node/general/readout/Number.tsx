// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, location, xy } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/common/readout/primitive";
import { telem } from "@/telem/aether";
import { Readout } from "@/vis/readout";
import { Value } from "@/vis/value";

// A percentage with no width of its own holds 100.
const PERCENT = { lower: 0, upper: 100 };

/** Number draws the latest sample of a numeric channel on the canvas. */
export const Number = ({
  loading,
  unreadable,
  position = xy.ZERO,
  ...rest
}: KindProps): ReactElement => {
  const {
    nodeKey,
    look,
    config: {
      channel,
      rollingAverage,
      precision,
      notation,
      redline,
      stalenessTimeout,
      strokeColor,
      fillColor,
      inlineSize,
      units,
    },
  } = rest;
  const [stroke, fill] = Color.useValues([strokeColor, fillColor]);
  // The box is empty until the first measure, and nothing draws in an empty box.
  const { ref, box: content } = BasePrimitive.useCanvasBox<HTMLDivElement>(position);
  const [offNominal, setOffNominal] = useState(false);
  const faded = Lens.useFaded(nodeKey);
  const source = telem.streamChannelValue({ channel, rollingAverage, units });
  const { unit } = Readout.useUnit(channel, units);
  const {
    width,
    groupWidth,
    stale,
    received,
    units: shown = unit,
  } = Value.use({
    aetherKey: nodeKey,
    faded,
    look,
    fill,
    box: loading ? box.ZERO : content,
    telem: source,
    precision,
    notation,
    group: {
      width: inlineSize,
      range: unit === "%" ? PERCENT : undefined,
      units: unit,
    },
    location: location.CENTER,
    stalenessTimeout,
    placeholder: Readout.PLACEHOLDER,
  });
  Lens.useReport(nodeKey, {
    reading: true,
    offNominal: offNominal && redline.bands.length > 0,
    lost:
      unreadable || Lens.isLost({ channel, stale, received, deleted: rest.deleted }),
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      missing={!received && !unreadable}
      unreadable={unreadable}
      width={groupWidth == null ? undefined : width}
      minWidth={groupWidth ?? inlineSize}
      units={shown}
      strokeColor={stroke}
      fillColor={fill}
      strip={
        redline.bands.length > 0 ? (
          <Primitive.Strip
            aetherKey={`${nodeKey}-strip`}
            position={position}
            loading={loading}
            faded={faded}
            source={source}
            scale={redline}
            stalenessTimeout={stalenessTimeout}
            onOffNominalChange={setOffNominal}
          />
        ) : undefined
      }
    >
      <div ref={ref} className={CSS.BE("readout", "number")} />
    </Frame>
  );
};

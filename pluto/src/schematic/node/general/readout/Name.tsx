// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { location, primitive, type text, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Options } from "@/schematic/node/common/options";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Telem } from "@/schematic/node/common/telem";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { StateIndicator } from "@/vis/stateIndicator";
import { Value } from "@/vis/value";

interface UnnamedProps {
  nodeKey: string;
  channel: channel.Key;
  position: xy.XY;
  level: text.Level;
  color?: Value.UseProps["color"];
}

// Unnamed draws the number of a channel that names no entry where a name would show. It
// holds the room that the number needs, so the box widens to fit it.
const Unnamed = ({
  nodeKey,
  channel,
  position,
  level,
  color,
}: UnnamedProps): ReactElement => {
  const { ref, box } = BasePrimitive.useCanvasBox<HTMLDivElement>(position);
  const faded = Lens.useFaded(nodeKey);
  const { width } = Value.use({
    aetherKey: `${nodeKey}-unnamed`,
    faded,
    level,
    color,
    box,
    location: location.CENTER,
    telem: Value.stringSource({ channel }),
    minWidth: 0,
    placeholder: Primitive.PLACEHOLDER,
  });
  return (
    <div
      ref={ref}
      className={CSS.BE("readout", "number")}
      style={{ minWidth: width }}
    />
  );
};

/**
 * Name shows the name of the entry that the latest sample of a channel matches. A
 * sample that matches none shows as a number.
 */
export const Name = ({
  loading,
  position = xy.ZERO,
  ...rest
}: KindProps): ReactElement => {
  const {
    nodeKey,
    config: {
      channel,
      enumeration,
      stalenessTimeout,
      level,
      textColor,
      strokeColor,
      fillColor,
      inlineSize,
    },
  } = rest;
  const resolve = Color.useResolve();
  const options = Options.use(enumeration);
  const { key, unmatched, stale } = StateIndicator.use({
    aetherKey: nodeKey,
    source: Telem.numberSource(channel),
    options: options.states,
    stalenessTimeout,
  });
  const ready = !loading && !options.loading;
  const entry = ready ? options.states.find((s) => s.key === key) : undefined;
  // An enumeration with no entries names nothing, so each sample shows as a number.
  const unnamed = ready && (unmatched || options.states.length === 0);
  const color = resolve(textColor);
  const unknown = ready && entry == null && primitive.isNonZero(channel);
  Lens.useReport(nodeKey, {
    reading: true,
    offNominal: entry?.abnormal,
    lost: stale || unknown || rest.deleted,
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      unknown={unknown}
      minWidth={inlineSize ?? Primitive.DEFAULT_WIDTH}
      names={options.states.map(Options.optionName)}
      strokeColor={resolve(strokeColor)}
      fillColor={resolve(fillColor)}
      strip={
        options.states.some((s) => s.color != null) ? (
          <Primitive.StateStrip value={entry?.color} />
        ) : undefined
      }
    >
      {entry != null && (
        <Text.Text level={level} variant="numeric" color={color}>
          {Options.optionName(entry)}
        </Text.Text>
      )}
      {ready && entry == null && !unnamed && <Primitive.Placeholder level={level} />}
      {unnamed && (
        <Unnamed
          nodeKey={nodeKey}
          channel={channel}
          position={position}
          level={level}
          color={color}
        />
      )}
    </Frame>
  );
};

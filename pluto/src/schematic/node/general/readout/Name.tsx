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
import { primitive, type text, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Options } from "@/schematic/node/common/options";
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

// Unnamed draws the number of a channel that names no entry. It holds the room that the
// number needs, so the box widens to fit it.
const Unnamed = ({
  nodeKey,
  channel,
  position,
  level,
  color,
}: UnnamedProps): ReactElement => {
  const { width } = Value.use({
    aetherKey: `${nodeKey}-unnamed`,
    level,
    color,
    box: Primitive.numberBox(position, level, 1),
    telem: Value.stringSource({ channel }),
    minWidth: 0,
  });
  return <div className={CSS.BE("readout", "number")} style={{ width }} />;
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
  return (
    <Frame
      {...rest}
      stale={stale}
      unknown={ready && entry == null && primitive.isNonZero(channel)}
      width={inlineSize}
      names={options.states.map(Options.optionName)}
      entryColor={entry?.color}
      fillColor={resolve(fillColor)}
    >
      {entry != null && (
        <Text.Text level={level} variant="numeric" color={color}>
          {Options.optionName(entry)}
        </Text.Text>
      )}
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

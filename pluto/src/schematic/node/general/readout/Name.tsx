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
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { location, type text, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { telem } from "@/telem/aether";
import { Options } from "@/vis/options";
import { Readout } from "@/vis/readout";
import { Value } from "@/vis/value";

interface UnnamedProps {
  nodeKey: string;
  channel: channel.Key;
  position: xy.XY;
  level: text.Level;
  color?: Value.UseProps["color"];
  fill?: Value.UseProps["fill"];
}

// Unnamed draws the number of a channel that names no entry where a name would show. It
// holds the room that the number needs, so the box widens to fit it.
const Unnamed = ({
  nodeKey,
  channel,
  position,
  level,
  color,
  fill,
}: UnnamedProps): ReactElement => {
  const { ref, box } = BasePrimitive.useCanvasBox<HTMLDivElement>(position);
  const faded = Lens.useFaded(nodeKey);
  const { width } = Value.use({
    aetherKey: `${nodeKey}-unnamed`,
    faded,
    level,
    color,
    fill,
    box,
    location: location.CENTER,
    telem: telem.streamChannelValue({ channel }),
    minWidth: 0,
    placeholder: Readout.PLACEHOLDER,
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
  const t = Theming.use();
  const { states, ready, entry, unnamed, stale, received } = Readout.useEntry({
    aetherKey: nodeKey,
    loading,
    channel,
    enumeration,
    stalenessTimeout,
  });
  const color = resolve(textColor);
  const fill = resolve(fillColor);
  const unmatched = ready && received && entry == null;
  Lens.useReport(nodeKey, {
    reading: true,
    offNominal: entry?.abnormal,
    lost: unmatched || Lens.isLost({ channel, stale, received, deleted: rest.deleted }),
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      missing={!received}
      unmatched={unmatched}
      minWidth={inlineSize ?? Primitive.DEFAULT_WIDTH}
      names={states.map(Options.optionName)}
      strokeColor={resolve(strokeColor)}
      fillColor={fill}
      strip={
        states.some((s) => s.color != null) ? (
          <Primitive.StateStrip value={entry?.color} />
        ) : undefined
      }
    >
      {entry != null && (
        <Text.Text
          level={level}
          variant="numeric"
          color={color ?? theme.textOn(t, t.colors.gray.l11, fill)}
        >
          {Options.optionName(entry)}
        </Text.Text>
      )}
      {ready && entry == null && !unnamed && (
        <Readout.Placeholder level={level} fill={fill} />
      )}
      {unnamed && (
        <Unnamed
          nodeKey={nodeKey}
          channel={channel}
          position={position}
          level={level}
          color={color}
          fill={fill}
        />
      )}
    </Frame>
  );
};

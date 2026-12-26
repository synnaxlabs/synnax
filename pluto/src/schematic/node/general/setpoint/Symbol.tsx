// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { useResize } from "@synnaxlabs/lyra/hooks";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, primitive, xy } from "@synnaxlabs/x";
import { type ReactElement, type RefCallback, useState } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/setpoint/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { Value as BaseValue } from "@/vis/value";

// READOUT_INSET is the readout's margin, border, and padding.
const READOUT_INSET = 10;

interface UseReadbackProps {
  nodeKey: string;
  position?: xy.XY;
  channel: channel.Key;
  size: Component.Size;
  stalenessTimeout?: number;
}

interface UseReadbackReturn {
  stale: boolean;
  received: boolean;
  valueRef: RefCallback<HTMLParagraphElement>;
}

// useReadback draws the actual value on the canvas, so samples never re-render React.
// The offset moves the canvas text inset onto the readout's padding, under the field.
const useReadback = ({
  nodeKey,
  position,
  channel,
  size,
  stalenessTimeout,
}: UseReadbackProps): UseReadbackReturn => {
  const theme = Theming.use();
  const level = BasePrimitive.READOUT_LEVELS[size];
  const fontHeight = theme.typography[level].size * theme.sizes.base;
  const textInset = 6 + fontHeight * 0.75;
  const offset = xy.construct(READOUT_INSET - textInset, Component.HEIGHTS[size]);
  // offsetWidth ignores the diagram zoom, so it is in the same units as the box.
  const [cellWidth, setCellWidth] = useState(0);
  const valueRef = useResize<HTMLParagraphElement>((_, el) =>
    setCellWidth(el.offsetWidth),
  );
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = BaseValue.use({
    aetherKey: `${nodeKey}-readback`,
    faded,
    level,
    color: theme.colors.gray.l10,
    // The box ends at the value cell's right edge, and the clip keeps a long value
    // inside it.
    box: box.construct(xy.translate(position ?? xy.ZERO, offset), {
      height: BasePrimitive.readoutHeight(size),
      width: textInset + cellWidth,
    }),
    clip: true,
    telem: telem.streamChannelValue({ channel }),
    minWidth: 0,
    stalenessTimeout,
  });
  return { stale, received, valueRef };
};

export const Symbol = (
  props: NodeProps<schematic.SetpointNodeConfig>,
): ReactElement => {
  const {
    nodeKey,
    name,
    position,
    config: {
      orientation = "left",
      units,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      fillColor,
      size,
      disabled,
      onClickDelay,
      inlineSize,
    },
  } = props;
  const resolve = Color.useResolve();
  const sink = control.setChannelValue({ channel: commandChannel });
  const source = telem.streamChannelValue({ channel: commandChannel });
  const { set, value } = BaseSetpoint.use({ aetherKey: nodeKey, sink, source });
  const deleted = Channel.useAnyDeleted([stateChannel, commandChannel]);
  const { stale, received, valueRef } = useReadback({
    nodeKey,
    position,
    channel: stateChannel,
    size,
    stalenessTimeout,
  });
  const controlled = disabled ? [] : [commandChannel];
  const { lost: taken, guard } = Control.usePart(nodeKey, name, controlled);
  Lens.useReport(nodeKey, {
    control: primitive.isNonZero(commandChannel) && !disabled,
    reading: primitive.isNonZero(stateChannel),
    lost: taken || Lens.isLost({ channel: stateChannel, stale, received, deleted }),
  });
  return (
    <Control.Frame {...props} channels={controlled} deleted={deleted} stale={stale}>
      <Primitive.Setpoint
        onSend={guard(set)}
        value={value}
        units={units}
        fillColor={resolve(fillColor)}
        orientation={orientation}
        disabled={disabled || deleted}
        size={size}
        onClickDelay={onClickDelay}
        inlineSize={inlineSize}
        readback={
          stateChannel !== 0 && (
            <BasePrimitive.Readout size={size} units={units} valueRef={valueRef} />
          )
        }
      />
    </Control.Frame>
  );
};

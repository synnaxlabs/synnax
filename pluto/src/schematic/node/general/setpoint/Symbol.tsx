// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { useResize } from "@synnaxlabs/lyra/hooks";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, xy } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/setpoint/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Readout } from "@/vis/readout";
import { Setpoint } from "@/vis/setpoint";
import { Value } from "@/vis/value";

// READOUT_INSET is the readout's margin, border, and padding.
const READOUT_INSET = 10;

interface UseReadbackProps extends BasePrimitive.UseReadoutProps {
  /** The unit of the field, which the number shows in when it converts. */
  units: string;
}

interface UseReadbackReturn extends BasePrimitive.UseReadoutReturn {
  /** The unit that the number shows in. */
  units: string;
}

// useReadback draws the actual value on the canvas, so samples never re-render React.
// The offset moves the canvas text inset onto the readout's padding, under the field.
const useReadback = ({
  nodeKey,
  position,
  channel,
  units,
  size,
  stalenessTimeout,
}: UseReadbackProps): UseReadbackReturn => {
  const t = Theming.use();
  const fontSize = theme.fontSize(t, BasePrimitive.READOUT_LEVELS[size]);
  const textInset = 6 + fontSize * 0.75;
  const offset = xy.construct(READOUT_INSET - textInset, Component.HEIGHTS[size]);
  // offsetWidth ignores the diagram zoom, so it is in the same units as the box.
  const [cellWidth, setCellWidth] = useState(0);
  const valueRef = useResize<HTMLParagraphElement>((_, el) =>
    setCellWidth(el.offsetWidth),
  );
  const faded = Lens.useFaded(nodeKey);
  const {
    stale,
    received,
    units: shown = units,
  } = Value.use({
    aetherKey: `${nodeKey}-readback`,
    faded,
    look: { size: fontSize, weight: 400, color: t.colors.gray.l10 },
    // The box ends at the value cell's right edge, and the clip keeps a long value
    // inside it.
    box: box.construct(xy.translate(position ?? xy.ZERO, offset), {
      height: BasePrimitive.readoutHeight(size),
      width: textInset + cellWidth,
    }),
    clip: true,
    telem: telem.streamChannelValue({ channel, units }),
    minWidth: 0,
    stalenessTimeout,
  });
  return { stale, received, units: shown, valueRef };
};

export const Symbol = (
  props: NodeProps<schematic.SetpointNodeConfig>,
): ReactElement => {
  const {
    nodeKey,
    position,
    config: {
      orientation = "left",
      units,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      fillColor,
      size,
      onClickDelay,
      inlineSize,
    },
  } = props;
  const resolve = Color.useResolve();
  // The field, its last command, and the command it sends are all in this unit.
  const { unit } = Readout.useUnit(commandChannel, units);
  const sink = control.setChannelValue({ channel: commandChannel, units: unit });
  const source = telem.streamChannelValue({
    channel: commandChannel,
    units: unit,
    shortest: true,
  });
  const { set, value } = Setpoint.use({ aetherKey: nodeKey, sink, source });
  const {
    valueRef,
    units: readbackUnit,
    ...readback
  } = useReadback({
    nodeKey,
    position,
    channel: stateChannel,
    units: unit,
    size,
    stalenessTimeout,
  });
  const { guard, disabled, ...field } = Control.useField(props, readback);
  return (
    <Control.Field {...props} {...field}>
      <Primitive.Setpoint
        onSend={guard(set)}
        value={value}
        units={unit}
        fillColor={resolve(fillColor)}
        orientation={orientation}
        disabled={disabled}
        size={size}
        onClickDelay={onClickDelay}
        inlineSize={inlineSize}
        readback={
          stateChannel !== 0 && (
            <BasePrimitive.Readout
              size={size}
              units={readbackUnit}
              valueRef={valueRef}
            />
          )
        }
      />
    </Control.Field>
  );
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  label: _label,
  fillColor,
  ...rest
}: schematic.SetpointNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Primitive.Setpoint
      {...rest}
      fillColor={resolve(fillColor)}
      onSend={() => {}}
      className={CSS.BM("setpoint", "preview")}
      disabled
    />
  );
};

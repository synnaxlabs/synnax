// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, primitive, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/setpoint/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Command } from "@/vis/command";
import type { command } from "@/vis/command/aether";
import { Readout } from "@/vis/readout";
import { Setpoint } from "@/vis/setpoint";
import { Value } from "@/vis/value";

interface UseReadbackProps extends BasePrimitive.UseReadoutProps {
  /** What the field shows and sent, in the unit of the field. */
  draft: Command.Draft<number>;
  /** The unit of the field, which the number shows in when it converts. */
  units: string;
}

interface UseReadbackReturn extends BasePrimitive.UseReadoutReturn {
  /** The unit of a number that shows in another than the field. Empty otherwise. */
  units: string;
  wait: command.WaitPhase;
}

// useReadback draws the actual value on the canvas, so samples never re-render React.
const useReadback = ({
  nodeKey,
  position,
  channel,
  units,
  size,
  stalenessTimeout,
  draft: { asked, sent },
}: UseReadbackProps): UseReadbackReturn => {
  const look = BasePrimitive.readoutLook(Theming.use(), size);
  const cell = BasePrimitive.useCanvasBox<HTMLParagraphElement>(position);
  // The canvas insets a number, and its sign hangs in that space. The box starts that
  // much before the cell, so the digits start where the text of the field does.
  const inset = 6 + look.size * 0.75;
  const faded = Lens.useFaded(nodeKey);
  const {
    stale,
    received,
    wait,
    units: shown = units,
  } = Value.use({
    aetherKey: `${nodeKey}-readback`,
    faded,
    look,
    box: box.construct(xy.translate(box.topLeft(cell.box), { x: -inset, y: 0 }), {
      height: box.height(cell.box),
      width: inset + box.width(cell.box),
    }),
    clip: true,
    asked: asked ?? undefined,
    sent: primitive.isZero(channel) ? undefined : sent,
    telem: telem.streamChannelValue({ channel, units }),
    minWidth: 0,
    stalenessTimeout,
  });
  return {
    stale,
    received,
    wait,
    units: shown === units ? "" : shown,
    valueRef: cell.ref,
  };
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
      step,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      fillColor,
      size,
      onClickDelay,
      inlineSize,
    },
  } = props;
  const [fill] = Color.useValues([fillColor]);
  // The field, its last command, and the command it sends are all in this unit.
  const { unit } = Readout.useUnit(commandChannel, units);
  const sink = control.setChannelValue({ channel: commandChannel, units: unit });
  const source = telem.streamChannelValue({
    channel: commandChannel,
    units: unit,
    shortest: true,
  });
  const { set, value } = Setpoint.use({ aetherKey: nodeKey, sink, source });
  const part = Control.useCommand(props);
  const { guard, disabled, lost } = part;
  const draft = Command.useDraft(value, {
    lost,
    channels: [commandChannel, stateChannel],
  });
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
    draft,
  });
  const field = Control.useField(props, part, readback);
  return (
    <Control.Field {...props} {...field}>
      <Primitive.Setpoint
        onSend={guard(set)}
        draft={draft}
        units={unit}
        step={step}
        fillColor={fill}
        orientation={orientation}
        disabled={disabled}
        waiting={readback.wait === "waiting"}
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
  const [fill] = Color.useValues([fillColor]);
  return (
    <Primitive.Setpoint
      {...rest}
      draft={Command.previewDraft<number>(null, true)}
      fillColor={fill}
      onSend={() => {}}
      className={CSS.BM("setpoint", "preview")}
      disabled
    />
  );
};

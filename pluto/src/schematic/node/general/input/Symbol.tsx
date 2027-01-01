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
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/input/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Command } from "@/vis/command";
import type { command } from "@/vis/command/aether";
import { Input } from "@/vis/input";
import { StringValue } from "@/vis/stringValue";

interface UseReadbackProps extends BasePrimitive.UseReadoutProps {
  draft: Command.Draft<string>;
}

interface UseReadbackReturn extends BasePrimitive.UseReadoutReturn {
  wait: command.WaitPhase;
}

const useReadback = ({
  nodeKey,
  position,
  channel,
  size,
  stalenessTimeout,
  draft: { asked, sent },
}: UseReadbackProps): UseReadbackReturn => {
  const t = Theming.use();
  const cell = BasePrimitive.useCanvasBox<HTMLParagraphElement>(position);
  const faded = Lens.useFaded(nodeKey);
  const { stale, received, wait } = StringValue.use({
    aetherKey: `${nodeKey}-readback`,
    faded,
    box: cell.box,
    telem: telem.streamChannelStringValue({ channel }),
    look: BasePrimitive.readoutLook(t, size),
    asked: asked?.value,
    sent: primitive.isZero(channel) ? undefined : sent,
    stalenessTimeout,
  });
  return { stale, received, wait, valueRef: cell.ref };
};

export const Symbol = (props: NodeProps<schematic.InputNodeConfig>): ReactElement => {
  const {
    nodeKey,
    position,
    config: {
      label: _label,
      control: _control,
      places: _places,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      size,
      inlineSize,
      fillColor,
      ...rest
    },
  } = props;
  const [fill] = Color.useValues([fillColor]);
  const sink = control.setChannelStringValue({ channel: commandChannel });
  const source = telem.streamChannelStringValue({ channel: commandChannel });
  const { set, value } = Input.use({ aetherKey: nodeKey, sink, source });
  // The field shows a missing value as empty, so the two compare equal.
  const part = Control.useCommand(props);
  const { guard, disabled, lost } = part;
  const draft = Command.useDraft(value ?? "", {
    lost,
    channels: [commandChannel, stateChannel],
  });
  const { valueRef, ...readback } = useReadback({
    nodeKey,
    position,
    channel: stateChannel,
    size,
    stalenessTimeout,
    draft,
  });
  const field = Control.useField(props, part, readback);
  return (
    <Control.Field {...props} {...field}>
      <Primitive.Input
        onSend={guard(set)}
        fillColor={fill}
        draft={draft}
        size={size}
        inlineSize={inlineSize}
        readback={
          stateChannel !== 0 && (
            <BasePrimitive.Readout size={size} valueRef={valueRef} />
          )
        }
        {...rest}
        disabled={disabled}
        waiting={readback.wait === "waiting"}
      />
    </Control.Field>
  );
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  fillColor,
  orientation,
  size,
}: schematic.InputNodeConfig): ReactElement => {
  const [fill] = Color.useValues([fillColor]);
  return (
    <Primitive.Input
      draft={Command.previewDraft("send message", true)}
      fillColor={fill}
      orientation={orientation}
      size={size}
      disabled
      className={CSS.BM("input-symbol", "preview")}
    />
  );
};

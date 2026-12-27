// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { xy } from "@synnaxlabs/x";
import type { ReactElement, RefCallback } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/input/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control as aetherControl } from "@/telem/control/aether";
import { Input as InputTelem } from "@/vis/input";
import { StringValue } from "@/vis/stringValue";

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

const useReadback = ({
  nodeKey,
  position,
  channel,
  size,
  stalenessTimeout,
}: UseReadbackProps): UseReadbackReturn => {
  const theme = Theming.use();
  const cell = BasePrimitive.useCanvasBox<HTMLParagraphElement>(position);
  const faded = Lens.useFaded(nodeKey);
  const { stale, received } = StringValue.use({
    aetherKey: `${nodeKey}-readback`,
    faded,
    box: cell.box,
    telem: telem.streamChannelStringValue({ channel }),
    level: BasePrimitive.READOUT_LEVELS[size],
    color: theme.colors.gray.l10,
    stalenessTimeout,
  });
  return { stale, received, valueRef: cell.ref };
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
  const resolve = Color.useResolve();
  const sink = aetherControl.setChannelStringValue({ channel: commandChannel });
  const source = telem.streamChannelStringValue({ channel: commandChannel });
  const { set, value } = InputTelem.use({ aetherKey: nodeKey, sink, source });
  const { stale, received, valueRef } = useReadback({
    nodeKey,
    position,
    channel: stateChannel,
    size,
    stalenessTimeout,
  });
  const { guard, disabled, ...field } = Control.useField(props, { stale, received });
  return (
    <Control.Field {...props} {...field}>
      <Primitive.Input
        onSend={guard(set)}
        fillColor={resolve(fillColor)}
        value={value}
        size={size}
        inlineSize={inlineSize}
        readback={
          stateChannel !== 0 && (
            <BasePrimitive.Readout size={size} valueRef={valueRef} />
          )
        }
        {...rest}
        disabled={disabled}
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
  const resolve = Color.useResolve();
  return (
    <Primitive.Input
      value="send message"
      fillColor={resolve(fillColor)}
      orientation={orientation}
      size={size}
      disabled
      className={CSS.BM("input-symbol", "preview")}
    />
  );
};

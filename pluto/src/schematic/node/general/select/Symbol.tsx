// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { Lens } from "@/schematic/lens";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/select/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Options } from "@/vis/options";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { StateIndicator } from "@/vis/stateIndicator";

export const Symbol = (props: NodeProps<schematic.SelectNodeConfig>): ReactElement => {
  const {
    nodeKey,
    name,
    config: {
      orientation = "left",
      fillColor,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      enumeration,
      size,
      disabled,
      inlineSize,
      onClickDelay,
    },
  } = props;
  const resolve = Color.useResolve();
  const { states: options } = Options.use(enumeration);
  const sink = control.setChannelValue({ channel: commandChannel });
  const source = telem.streamChannelValue({ channel: commandChannel });
  const { set, value } = BaseSetpoint.use({ aetherKey: nodeKey, sink, source });
  const { key: readbackKey, stale } = StateIndicator.use({
    aetherKey: `${nodeKey}-readback`,
    source: telem.streamChannelValue({ channel: stateChannel }),
    options,
    stalenessTimeout,
  });
  const deleted = Channel.useAnyDeleted([stateChannel, commandChannel]);
  const readback = options.find((o) => o.key === readbackKey);
  const target = options.find((o) => o.value === value)?.key ?? null;
  const controlled = disabled ? [] : [commandChannel];
  const { lost: taken, guard } = Control.usePart(nodeKey, name, controlled);
  Lens.useReport(nodeKey, {
    control: primitive.isNonZero(commandChannel) && !disabled,
    reading: primitive.isNonZero(stateChannel),
    offNominal: readback?.abnormal,
    lost:
      taken ||
      Lens.isLost({
        channel: stateChannel,
        stale,
        received: readback != null,
        deleted,
      }),
  });
  return (
    <Control.Frame {...props} channels={controlled} deleted={deleted} stale={stale}>
      <Primitive.Select
        value={target}
        onSend={guard(set)}
        fillColor={resolve(fillColor)}
        orientation={orientation}
        disabled={disabled || deleted}
        options={options}
        size={size}
        inlineSize={inlineSize}
        onClickDelay={onClickDelay}
        readback={
          stateChannel !== 0 && (
            <BasePrimitive.Readout
              size={size}
              value={readback == null ? "-" : Options.optionName(readback)}
            />
          )
        }
      />
    </Control.Frame>
  );
};

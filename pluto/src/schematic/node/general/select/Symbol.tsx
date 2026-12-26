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
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/select/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { Command } from "@/vis/command";
import { Options } from "@/vis/options";
import { Setpoint as BaseSetpoint } from "@/vis/setpoint";
import { StateIndicator } from "@/vis/stateIndicator";

export const Symbol = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: {
    label,
    orientation = "left",
    control,
    places,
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
}: NodeProps<schematic.SelectNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const { states: options } = Options.use(enumeration);
  const sink = Command.numberSink(commandChannel);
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
  const resize = Grid.useInlineResize(inlineSize, (inlineSize) =>
    onConfigChange({ inlineSize }),
  );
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
    <Grid.Grid
      nodeKey={nodeKey}
      allowRotate={false}
      editable={selected}
      places={places}
      onPlacesChange={onConfigChange}
      {...resize}
    >
      <Control.State
        nodeKey={nodeKey}
        config={control}
        channels={controlled}
        deleted={deleted}
      />
      <Indicator.Corner stale={stale} />
      {deleted && <Deleted.Item />}
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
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
    </Grid.Grid>
  );
};

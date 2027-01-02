// Copyright 2027 Synnax Labs, Inc.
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

import { Color } from "@/color";
import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { Control } from "@/schematic/node/common/control";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/select/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { Command } from "@/vis/command";
import { command } from "@/vis/command/aether";
import { Options } from "@/vis/options";
import { Readout } from "@/vis/readout";
import { Setpoint } from "@/vis/setpoint";
import { stateIndicator } from "@/vis/stateIndicator/aether";

export const Symbol = (props: NodeProps<schematic.SelectNodeConfig>): ReactElement => {
  const {
    nodeKey,
    config: {
      orientation = "left",
      fillColor,
      commandChannel,
      stateChannel,
      stalenessTimeout,
      enumeration,
      units,
      size,
      inlineSize,
      onClickDelay,
    },
  } = props;
  const [fill] = Color.useValues([fillColor]);
  const { unit: recorded } = Readout.useUnit(commandChannel);
  // Units that do not convert stay, so the command fails and sends no other quantity.
  const unit = units || recorded;
  const sink = control.setChannelValue({ channel: commandChannel, units: unit });
  const source = telem.streamChannelValue({
    channel: commandChannel,
    units: unit,
    shortest: unit !== "",
  });
  const { set, value } = Setpoint.use({ aetherKey: nodeKey, sink, source });
  const {
    states: options,
    ready,
    entry: readback,
    stale,
    received,
  } = Readout.useEntry({
    aetherKey: `${nodeKey}-readback`,
    loading: false,
    channel: stateChannel,
    enumeration,
    units: unit,
    stalenessTimeout,
  });
  const target = stateIndicator.optionOf(options, value)?.key ?? null;
  const part = Control.useCommand(props);
  const { guard, disabled, lost } = part;
  const draft = Command.useDraft(target, {
    lost,
    channels: [commandChannel, stateChannel],
  });
  const reports = primitive.isNonZero(stateChannel);
  const hasStrip = reports && Options.hasColors(options);
  Keepout.useRefit(nodeKey, hasStrip);
  const wait = Command.useWait({
    sent: draft.sent,
    reports,
    reported: readback?.key ?? null,
  });
  const field = Control.useField(props, part, {
    stale,
    received,
    unmatched: ready && received && readback == null,
    offNominal: readback?.abnormal,
    wait,
  });
  return (
    <Control.Field {...props} {...field}>
      <Primitive.Select
        draft={draft}
        onSend={guard(set)}
        fillColor={fill}
        orientation={orientation}
        disabled={disabled}
        waiting={wait === "waiting"}
        options={options}
        size={size}
        inlineSize={inlineSize}
        onClickDelay={onClickDelay}
        readback={
          reports && (
            <BasePrimitive.Readout
              size={size}
              value={readback == null ? "-" : Options.optionName(readback)}
              agrees={command.showsCheck(draft.asked?.value, readback?.key, stale)}
            />
          )
        }
        strip={
          hasStrip ? (
            <BasePrimitive.ControlStrip
              value={readback?.color}
              strokeColor={disabled ? undefined : fill}
            />
          ) : undefined
        }
      />
    </Control.Field>
  );
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  fillColor,
  size,
}: schematic.SelectNodeConfig): ReactElement => {
  const [fill] = Color.useValues([fillColor]);
  return (
    <Primitive.Select
      draft={Command.previewDraft<string>(null, true)}
      onSend={() => {}}
      options={[]}
      fillColor={fill}
      size={size}
      disabled
      className={CSS.BM("select-symbol", "preview")}
    />
  );
};

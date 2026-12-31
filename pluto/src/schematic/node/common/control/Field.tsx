// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Lens } from "@/schematic/lens";
import { State, usePart } from "@/schematic/node/common/control/State";
import { Grid } from "@/schematic/node/common/grid";
import { Shell } from "@/schematic/node/common/shell";
import type { NodeProps } from "@/schematic/node/spec";
import { Diagram } from "@/vis/diagram";

type FieldConfig = Pick<
  schematic.InputNodeConfig,
  | "label"
  | "control"
  | "places"
  | "inlineSize"
  | "commandChannel"
  | "stateChannel"
  | "disabled"
>;

export interface Readback {
  stale: boolean;
  /** received is true once a sample of the state channel has arrived. */
  received: boolean;
  /** unmatched is true when the symbol has no name for the value it reads back. */
  unmatched?: boolean;
  offNominal?: boolean;
}

export interface UseFieldReturn extends Pick<
  FieldProps,
  "channels" | "deleted" | "unset" | "stale" | "missing" | "unmatched"
> {
  /** guard returns a send function that takes no command while another has control. */
  guard: ReturnType<typeof usePart>["guard"];
  /** disabled is true when the field takes no command. */
  disabled: boolean;
}

/**
 * useField registers a symbol that sends commands to one channel and reads back another
 * as a part under control, and tells the lens what it shows.
 */
export const useField = (
  {
    nodeKey,
    name,
    config: { commandChannel, stateChannel, disabled },
  }: Pick<NodeProps<FieldConfig>, "nodeKey" | "name" | "config">,
  { stale, received, unmatched = false, offNominal }: Readback,
): UseFieldReturn => {
  const deleted = [...Channel.useDeletedKeys([stateChannel, commandChannel])];
  const isDeleted = deleted.length > 0;
  const unset = !disabled && primitive.isZero(commandChannel);
  const { editable } = Diagram.useContext();
  const channels = disabled ? [] : [commandChannel];
  const { lost, guard } = usePart(nodeKey, name, channels);
  Lens.useReport(nodeKey, {
    control: primitive.isNonZero(commandChannel) && !disabled,
    reading: primitive.isNonZero(stateChannel),
    offNominal,
    lost:
      lost ||
      unmatched ||
      Lens.isLost({ channel: stateChannel, stale, received, deleted: isDeleted }),
  });
  return {
    channels,
    deleted,
    unset,
    stale,
    missing: !received,
    unmatched,
    guard,
    disabled: disabled || isDeleted || (unset && !editable),
  };
};

export interface FieldProps
  extends
    Pick<
      NodeProps<FieldConfig>,
      "nodeKey" | "name" | "onNameChange" | "onConfigChange" | "selected" | "config"
    >,
    Pick<Shell.ShellProps, "children">,
    Required<Pick<Shell.ShellProps, "deleted" | "unset">>,
    Pick<Readback, "stale"> {
  /** Whether the state channel has sent nothing yet. */
  missing: boolean;
  /** Whether the symbol has no name for the value of the state channel. */
  unmatched: boolean;
  /** channels are the channels that the symbol sends commands to. */
  channels: channel.Key[];
}

/**
 * Field is the shell of a symbol that sends commands and reads back a value, with its
 * control state. A drag changes the inline size of the symbol.
 */
export const Field = ({
  channels,
  stale,
  missing,
  unmatched,
  ...rest
}: FieldProps): ReactElement => {
  const {
    nodeKey,
    onConfigChange,
    config: { control, inlineSize, stateChannel },
    deleted,
  } = rest;
  const resize = Grid.useInlineResize(inlineSize, (inlineSize) =>
    onConfigChange({ inlineSize }),
  );
  return (
    <Shell.Shell
      {...rest}
      grid={{ allowRotate: false, ...resize }}
      stale={stale ? [stateChannel] : []}
      missing={missing ? [stateChannel] : []}
      unmatched={unmatched ? [stateChannel] : []}
      leading={
        <State
          nodeKey={nodeKey}
          config={control}
          channels={channels}
          deleted={deleted.length > 0}
        />
      }
    />
  );
};

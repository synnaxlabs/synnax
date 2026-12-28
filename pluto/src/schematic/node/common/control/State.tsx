// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";
import type { ComponentPropsWithoutRef, ReactElement } from "react";

import { Control } from "@/schematic/control";
import { Keepout } from "@/schematic/keepout";
import { Grid } from "@/schematic/node/common/grid";
import { Control as BaseControl } from "@/telem/control";

export const { usePart } = BaseControl.Parts;

export const stateConfigZ = schematic.controlStateConfigZ;
export type StateConfig = schematic.ControlStateConfig;

export interface State {
  nodeKey: string;
  config: StateConfig;
  /** channels are the channels that the symbol sends commands to. */
  channels: channel.Key[];
  /** deleted is true when the Core deleted a channel of the symbol. The icon hides. */
  deleted?: boolean;
}

/**
 * @returns whether a symbol draws its control state.
 * @param channels - The channels that the symbol sends commands to.
 * @param deleted - Whether the Core deleted a channel of the symbol.
 */
export const isDrawn = (channels: channel.Key[], deleted: boolean): boolean =>
  !deleted && channels.some(primitive.isNonZero);

interface InternalProps
  extends
    Pick<Control.IconProps, "part" | "concealed">,
    Omit<ComponentPropsWithoutRef<"button">, "color" | "onClick" | "part"> {}

const Internal = (props: InternalProps): ReactElement => {
  const { side, floating } = Grid.useSlot();
  // The setting can leave every size as it is, so nothing else measures the icon.
  Keepout.useRefit(props.part, props.concealed);
  return (
    <Control.Icon
      side={side}
      floating={floating}
      // The grid gives a press handler to an item only while a person can drag it.
      movable={props.onPointerDown != null}
      {...props}
    />
  );
};

/** State is the icon of who has control of a symbol that sends commands. */
export const State = Grid.createItem<State>(
  ({ nodeKey, config, channels, deleted = false }) => {
    if (!isDrawn(channels, deleted)) return null;
    return (
      <Grid.Item itemKey="control" location="bottom" floating>
        <Internal part={nodeKey} concealed={config.hidden} />
      </Grid.Item>
    );
  },
);
State.displayName = "Control.State";

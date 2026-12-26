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
import type { ComponentPropsWithoutRef, PropsWithChildren, ReactElement } from "react";

import { Control } from "@/schematic/control";
import { Keepout } from "@/schematic/keepout";
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import type { NodeProps } from "@/schematic/node/spec";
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

type FrameConfig = Pick<
  schematic.InputNodeConfig,
  "label" | "control" | "places" | "inlineSize"
>;

export interface FrameProps
  extends
    Pick<
      NodeProps<FrameConfig>,
      "nodeKey" | "name" | "onNameChange" | "onConfigChange" | "selected"
    >,
    PropsWithChildren {
  config: FrameConfig;
  /** channels are the channels that the symbol sends commands to. */
  channels: channel.Key[];
  /** deleted is true when the Core deleted a channel of the symbol. */
  deleted: boolean;
  /** stale is true when the value that the symbol reads back is stale. */
  stale: boolean;
}

/**
 * Frame is the grid of a symbol that sends commands and reads back a value, with its
 * control state, its stale and deleted marks, and its label. A drag changes the
 * inline size of the symbol.
 */
export const Frame = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: { label, control, places, inlineSize },
  channels,
  deleted,
  stale,
  children,
}: FrameProps): ReactElement => {
  const resize = Grid.useInlineResize(inlineSize, (inlineSize) =>
    onConfigChange({ inlineSize }),
  );
  return (
    <Grid.Grid
      nodeKey={nodeKey}
      allowRotate={false}
      editable={selected}
      places={places}
      onPlacesChange={onConfigChange}
      {...resize}
    >
      <State nodeKey={nodeKey} config={control} channels={channels} deleted={deleted} />
      <Indicator.Corner stale={stale} />
      {deleted && <Deleted.Item />}
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
      {children}
    </Grid.Grid>
  );
};

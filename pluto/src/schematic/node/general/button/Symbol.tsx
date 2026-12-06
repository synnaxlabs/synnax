// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { ControlKey } from "@/schematic/controlKey";
import { Control } from "@/schematic/node/common/control";
import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Telem } from "@/schematic/node/common/telem";
import { Primitive } from "@/schematic/node/general/button/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { Button as BaseButton } from "@/vis/button";

export const Symbol = ({
  nodeKey,
  selected,
  onConfigChange,
  config: {
    label,
    orientation = "left",
    commandChannel,
    control,
    mode,
    fillColor,
    ...rest
  },
}: NodeProps<schematic.ButtonNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const sink = Telem.booleanSink(commandChannel);
  const handlers = BaseButton.use({ aetherKey: nodeKey, sink, mode });
  const deleted = Channel.useDeleted(commandChannel);
  ControlKey.useTargets(nodeKey, {
    whole: Primitive.pressPlan(mode, rest.onClickDelay, deleted, handlers),
  });
  return (
    <Grid.Grid
      orientation={orientation}
      onRotate={onConfigChange}
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
    >
      <Control.State
        config={control}
        channels={[commandChannel]}
        onChange={onConfigChange}
        deleted={deleted}
      />
      {deleted && <Deleted.Item />}
      <Primitive.Button
        label={label}
        mode={mode}
        {...handlers}
        orientation={orientation}
        fillColor={resolve(fillColor)}
        {...rest}
        disabled={deleted}
      />
    </Grid.Grid>
  );
};

/** Renders the button in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  fillColor,
  ...rest
}: schematic.ButtonNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return <Primitive.Button {...rest} fillColor={resolve(fillColor)} />;
};

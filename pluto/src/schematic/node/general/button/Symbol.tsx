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
import { Primitive } from "@/schematic/node/general/button/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { control as aetherControl } from "@/telem/control/aether";
import { Button as BaseButton } from "@/vis/button";

export const Symbol = ({
  nodeKey,
  name,
  selected,
  onConfigChange,
  config: {
    label,
    orientation = "left",
    commandChannel,
    control,
    places,
    mode,
    fillColor,
    ...rest
  },
}: NodeProps<schematic.ButtonNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const sink = aetherControl.setChannelValue({ channel: commandChannel });
  const { lost: taken, guard } = Control.usePart(nodeKey, name, [commandChannel]);
  const handlers = BaseButton.use({ aetherKey: nodeKey, sink, mode, guard });
  const deleted = Channel.useDeleted(commandChannel);
  Lens.useReport(nodeKey, {
    control: primitive.isNonZero(commandChannel),
    lost: taken || deleted,
  });
  return (
    <Grid.Grid
      orientation={orientation}
      onRotate={onConfigChange}
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
      places={places}
      onPlacesChange={onConfigChange}
    >
      <Control.State
        nodeKey={nodeKey}
        config={control}
        channels={[commandChannel]}
        deleted={deleted}
      />
      {deleted && <Deleted.Item />}
      <Primitive.Button
        label={label}
        text={label.text || name}
        mode={mode}
        orientation={orientation}
        fillColor={resolve(fillColor)}
        {...handlers}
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
  return <Primitive.Button {...rest} text="Button" fillColor={resolve(fillColor)} />;
};

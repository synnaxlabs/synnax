// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { dimensions } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import type { Config } from "@/schematic/node/groupBox/config";
import { Locked } from "@/schematic/node/groupBox/context";
import { Primitive } from "@/schematic/node/groupBox/Primitive";
import type { NodeProps } from "@/schematic/node/spec";

export const Symbol = ({
  nodeKey,
  name,
  selected,
  draggable,
  config,
  position,
  onConfigChange,
  onNameChange,
}: NodeProps<Config>): ReactElement => {
  const { wall } = config;
  const { member: locked, onItem: toggleLock } = Locked.useItem(nodeKey);
  const controls = Grid.useControlsContext();
  // A container keeps the size of its wall, so a resize sets it. A group fits its
  // members.
  const handleResize =
    wall == null
      ? undefined
      : (dimensions: dimensions.Dimensions) =>
          onConfigChange({ wall: { ...wall, dimensions } });
  return (
    <Grid.Grid
      allowCenter
      allowRotate={false}
      editable={selected}
      nodeKey={nodeKey}
      resizeValue={wall?.dimensions}
      onResize={handleResize}
    >
      <Primitive
        nodeKey={nodeKey}
        config={config}
        name={name}
        position={position}
        className={CSS.cls(CSS.selected(selected))}
        onConfigChange={onConfigChange}
        onNameChange={onNameChange}
      >
        {/* A group inside a locked group gets no chip. A locked box is not draggable
            but keeps its chip, so it can be unlocked. */}
        {selected && controls && (locked || draggable !== false) && (
          <button
            className={CSS.cls("nodrag", CSS.BE("group-box", "lock"))}
            onClick={toggleLock}
          >
            {locked ? <Icon.Lock /> : <Icon.Unlock />}
          </button>
        )}
      </Primitive>
    </Grid.Grid>
  );
};

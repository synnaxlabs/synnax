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

import { Color } from "@/color";
import { Grid } from "@/schematic/node/common/grid";
import { Label } from "@/schematic/node/common/label";
import type { NodeProps } from "@/schematic/node/spec";
import { Cylinder } from "@/schematic/node/vessels/cylinder/Primitive";

export const Symbol = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: {
    label,
    places,
    orientation = "left",
    fillColor,
    strokeColor,
    dimensions,
    borderRadius,
  },
}: NodeProps<schematic.CylinderNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Grid.Grid
      editable={selected}
      nodeKey={nodeKey}
      places={places}
      onPlacesChange={onConfigChange}
      orientation={orientation}
      onRotate={onConfigChange}
      resizeValue={dimensions}
      onResize={(dimensions) => onConfigChange({ dimensions })}
    >
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
      />
      <Cylinder
        orientation={orientation}
        strokeColor={resolve(strokeColor)}
        dimensions={dimensions}
        borderRadius={borderRadius}
        fillColor={resolve(fillColor)}
      />
    </Grid.Grid>
  );
};

/** Renders the cylinder in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  strokeColor,
  fillColor,
  ...rest
}: schematic.CylinderNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return (
    <Cylinder
      {...rest}
      strokeColor={resolve(strokeColor)}
      fillColor={resolve(fillColor)}
    />
  );
};

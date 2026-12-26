// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import type { bounds, dimensions, location } from "@synnaxlabs/x";
import { type CSSProperties, type FC, memo, type ReactElement } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import {
  drawnText,
  type TextHandlers,
  writeText,
} from "@/schematic/node/common/label/text";
import type { Primitive } from "@/schematic/node/common/primitive";
import type { NodeProps } from "@/schematic/node/spec";

export const configZ = schematic.labelConfigZ;
export type Config = schematic.LabelConfig;

/** The bounds of a stored wrap width in pixels. */
export const WRAP_WIDTH_BOUNDS: bounds.Bounds = { lower: 1, upper: 65535 };

/** The drag scale of a wrap width input. The scale from the bounds is too fast. */
export const WRAP_WIDTH_DRAG_SCALE = { x: 1, y: 0.5 };

/** The CSS text-align of each label alignment. Stretch sets none. */
export const TEXT_ALIGNS: Record<schematic.FlexAlignment, CSSProperties["textAlign"]> =
  { start: "start", center: "center", end: "end", stretch: undefined };

export interface LabelProps extends TextHandlers<Config> {
  config: Config;
  /** The name of the node, which the label draws unless it has its own text. */
  name: string;
  /** Where the label sits until a person moves it. */
  location?: location.Location;
}

interface InternalProps
  extends Omit<LabelProps, "location">, Omit<Text.EditableProps, "value" | "onChange"> {
  style?: CSSProperties;
}

const Internal = ({
  config,
  name,
  onChange,
  onNameChange,
  style: baseStyle,
  className,
  ...rest
}: InternalProps) => {
  const { level = "p", direction: dir, align, maxInlineSize } = config;
  const handleTextChange = (value: string) =>
    writeText(config, value, { onChange, onNameChange });
  const style = {
    textAlign: TEXT_ALIGNS[align],
    maxInlineSize,
    ...baseStyle,
  };
  return (
    <Text.Editable
      {...rest}
      style={style}
      alignSelf={align}
      className={CSS.cls(CSS.BE("symbol", "label"), CSS.dir(dir), className)}
      level={level}
      value={drawnText(config, name)}
      onChange={handleTextChange}
      allowEmpty
    />
  );
};

export const Label = Grid.createItem((props: LabelProps) => {
  const { location = "top", ...rest } = props;
  if (drawnText(rest.config, rest.name) === "") return null;
  return (
    <Grid.Item itemKey="label" location={location}>
      <Internal {...rest} />
    </Grid.Item>
  );
});
Label.displayName = "Label.GridItem";

export const labeledConfigZ = schematic.labeledConfigZ;
export type LabeledConfig = schematic.LabeledConfig;

interface LabeledOverrides<C extends LabeledConfig> {
  grid?: Pick<Grid.GridProps, "allowRotate" | "keepAspectRatio">;
  resizeValue: (config: C) => Grid.GridProps["resizeValue"];
  onResize: (dimensions: dimensions.Dimensions, config: C) => Partial<C>;
}

export const createLabeled = <C extends LabeledConfig>(
  BaseSymbol: FC<Omit<C, "label"> & Primitive.SVGBasedProps>,
  { grid, resizeValue, onResize }: LabeledOverrides<C>,
): FC<NodeProps<C>> => {
  // BaseSymbol's prop type is derived from C so callers are checked, but the node only
  // renders it with the shared SVG props; the config's symbol-specific fields reach it
  // at runtime via the rest spread.
  const Sym = BaseSymbol as FC<Primitive.SVGBasedProps>;
  const Inner = ({
    nodeKey,
    name,
    onNameChange,
    onConfigChange,
    selected,
    config,
  }: NodeProps<LabeledConfig>): ReactElement => {
    const { label, orientation = "left", places, ...rest } = config;
    return (
      <Grid.Grid
        {...grid}
        editable={selected}
        nodeKey={nodeKey}
        orientation={orientation}
        onRotate={onConfigChange}
        places={places}
        onPlacesChange={onConfigChange}
        resizeValue={resizeValue(config as C)}
        onResize={(d: dimensions.Dimensions) =>
          onConfigChange(onResize(d, config as C))
        }
      >
        <Label
          config={label}
          name={name}
          onChange={onConfigChange}
          onNameChange={onNameChange}
        />
        <Sym orientation={orientation} {...rest} />
      </Grid.Grid>
    );
  };
  const M = memo(Inner) as unknown as FC<NodeProps<C>>;
  M.displayName = BaseSymbol.displayName;
  return M;
};

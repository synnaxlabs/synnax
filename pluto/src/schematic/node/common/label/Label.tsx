// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { bounds, location } from "@synnaxlabs/x";
import type { ComponentPropsWithRef, CSSProperties, ReactNode } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import {
  drawnText,
  type TextHandlers,
  writeText,
} from "@/schematic/node/common/label/text";
import { Text as PText } from "@/text";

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
  /** What the label holds beside its text, which places itself. */
  children?: ReactNode;
}

export interface BodyProps
  extends
    Omit<LabelProps, "location">,
    Omit<ComponentPropsWithRef<"div">, "children" | "onChange"> {}

/** Body draws the text of a label, which a person edits with a double click. */
export const Body = ({
  config,
  name,
  onChange,
  onNameChange,
  children,
  className,
  ...rest
}: BodyProps) => {
  const { textStyle, textColor, direction: dir, align, maxInlineSize } = config;
  const { style, ...text } = PText.usePageProps(PText.useLook(textStyle, textColor));
  const handleTextChange = (value: string) =>
    writeText(config, value, { onChange, onNameChange });
  // The text is a field that a person edits, so what is beside it stays out of it.
  return (
    <Flex.Box
      {...rest}
      alignSelf={align}
      className={CSS.cls(CSS.BE("symbol", "label-item"), CSS.dir(dir), className)}
    >
      <Text.Editable
        {...text}
        style={{ ...style, textAlign: TEXT_ALIGNS[align], maxInlineSize }}
        className={CSS.cls(CSS.BE("symbol", "label"), CSS.dir(dir))}
        value={drawnText(config, name)}
        onChange={handleTextChange}
        allowEmpty
      />
      {children}
    </Flex.Box>
  );
};

export const Label = Grid.createItem((props: LabelProps) => {
  const { location = "top", ...rest } = props;
  if (drawnText(rest.config, rest.name) === "") return null;
  return (
    <Grid.Item
      itemKey="label"
      location={location}
      textDirection={rest.config.direction}
    >
      <Body {...rest} />
    </Grid.Item>
  );
});
Label.displayName = "Label.GridItem";

export const labeledConfigZ = schematic.labeledConfigZ;
export type LabeledConfig = schematic.LabeledConfig;

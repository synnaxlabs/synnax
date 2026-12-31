// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { FC, ReactElement } from "react";

import { Color } from "@/color";
import type { KindProps } from "@/schematic/node/general/readout/Frame";
import { Name } from "@/schematic/node/general/readout/Name";
import { Number } from "@/schematic/node/general/readout/Number";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { Text as TextKind } from "@/schematic/node/general/readout/Text";
import type { NodeProps } from "@/schematic/node/spec";
import { Text as PText } from "@/text";
import { Readout } from "@/vis/readout";

const KINDS: Record<Readout.Kind, FC<KindProps>> = {
  number: Number,
  text: TextKind,
  name: Name,
};

/** Symbol shows the latest sample of any channel. */
export const Symbol = (props: NodeProps<schematic.ReadoutNodeConfig>): ReactElement => {
  const { textStyle, textColor } = props.config;
  const { kind, ...state } = Readout.useKind(props.config);
  const look = PText.useLook(textStyle, textColor);
  const Kind = KINDS[kind];
  return <Kind {...props} {...state} look={look} />;
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  strokeColor,
  fillColor,
  textStyle,
  textColor,
  orientation,
  units,
  inlineSize,
}: schematic.ReadoutNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  const t = Theming.use();
  const fill = resolve(fillColor);
  const look = PText.useLook(textStyle, textColor);
  // Text on no fill takes the color of the page, as a drag preview has no theme.
  const autoColor = fill && theme.textOn(t, t.colors.gray.l11, fill);
  return (
    <Primitive.Readout
      strokeColor={resolve(strokeColor)}
      fillColor={fill}
      orientation={orientation}
      units={units}
      minWidth={inlineSize ?? Primitive.DEFAULT_WIDTH}
      look={look}
    >
      <Text.Text
        {...PText.usePageProps(look)}
        variant="numeric"
        color={look.color ?? autoColor}
      >
        50.00
      </Text.Text>
    </Primitive.Readout>
  );
};

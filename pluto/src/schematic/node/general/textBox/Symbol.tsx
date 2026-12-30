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

import { Grid } from "@/schematic/node/common/grid";
import { TextBox } from "@/schematic/node/general/textBox/Primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { Text } from "@/text";

export const Symbol = ({
  nodeKey,
  onConfigChange,
  config: {
    textStyle,
    textColor,
    inlineSize,
    align,
    autoFitDisabled,
    value,
    orientation,
  },
}: NodeProps<schematic.TextBoxNodeConfig>): ReactElement => {
  const look = Text.useLook(textStyle, textColor);
  return (
    <TextBox
      className={Grid.DRAG_HANDLE_CLASS}
      onChange={(value) => onConfigChange({ value })}
      value={value}
      look={look}
      key={nodeKey}
      inlineSize={inlineSize}
      align={align}
      autoFitDisabled={autoFitDisabled}
      orientation={orientation}
    />
  );
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  label: _label,
  textStyle,
  textColor,
  ...rest
}: schematic.TextBoxNodeConfig): ReactElement => {
  const look = Text.useLook(textStyle, textColor);
  return <TextBox {...rest} look={look} value="Text box" />;
};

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
import { Primitive } from "@/schematic/node/general/offPageReference/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { Text } from "@/text";

export const Symbol = ({
  name,
  onNameChange,
  onConfigChange,
  config: { label, orientation, fillColor, page, doubleClickNavigationDisabled },
}: NodeProps<schematic.OffPageReferenceNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const look = Text.useLook(label.textStyle, label.textColor);
  return (
    <Primitive.OffPageReference
      className={Grid.DRAG_HANDLE_CLASS}
      onLabelChange={(text) =>
        Label.writeText(label, text, { onChange: onConfigChange, onNameChange })
      }
      label={label.text || name}
      look={look}
      orientation={orientation}
      fillColor={resolve(fillColor)}
      linked={page.key.length > 0}
      pageType={page.type}
      title={Primitive.offPageReferenceTooltip(page, doubleClickNavigationDisabled)}
    />
  );
};

/** Renders the symbol in the symbol list, with its colors resolved for the theme. */
export const Preview = ({
  label: { textStyle, textColor },
  fillColor,
  ...rest
}: schematic.OffPageReferenceNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  const look = Text.useLook(textStyle, textColor);
  return (
    <Primitive.OffPageReference
      look={look}
      label="Off page"
      {...rest}
      fillColor={resolve(fillColor)}
      orientation="right"
    />
  );
};

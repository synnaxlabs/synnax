// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/textBox/textBox.css";

import type { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { color, direction } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Text as PText } from "@/text";
import type { text } from "@/text/aether";

interface RenderProps extends Omit<
  schematic.TextBoxNodeConfig,
  "variant" | "label" | "places" | "scale" | "textStyle" | "textColor"
> {
  look: text.Look;
  className?: string;
  onChange?: (value: string) => void;
}

export const TextBox = ({
  className,
  orientation = "left",
  inlineSize,
  look,
  autoFitDisabled,
  align = "center",
  value,
  onChange,
}: RenderProps): ReactElement => {
  const isVertical = direction.construct(orientation) === "y";
  // The box gives the text its color.
  const text = PText.usePageProps({ ...look, color: undefined });
  const size = autoFitDisabled ? inlineSize : "fit-content";
  const style: CSSProperties = {
    textAlign: align as CSSProperties["textAlign"],
    [Primitive.SYMBOL_COLOR]: color.rgbaString(look.color),
    ...(isVertical ? { height: size } : { width: size }),
  };

  return (
    <Primitive.Div
      style={style}
      orientation={orientation}
      className={CSS.cls(
        CSS.B("text-box"),
        CSS.symbolColored,
        CSS.loc(orientation),
        className,
      )}
    >
      <Handle.Rectangle
        orientation={orientation}
        left={0}
        top={0}
        right={100}
        bottom={100}
      />
      <Text.MaybeEditable
        className={CSS.BE("symbol", "label")}
        {...text}
        value={value ?? ""}
        onChange={onChange}
      />
    </Primitive.Div>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, lineplot, type text } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { Text as Base } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { ReactElement } from "react";

import { useGridEntry } from "@/lineplot/Frame";
import { Text } from "@/text";

const DEFAULT_STYLE = lineplot.titleZ.shape.textStyle.parse(undefined);

/** The space above and below the title together, in pixels. */
const PADDING = 12;

export interface TitleProps extends Omit<
  Base.MaybeEditableProps,
  "level" | "weight" | "color" | "style"
> {
  textStyle?: text.Ref;
  /** The color of the title. Absent takes the color of the style, or of the theme. */
  textColor?: color.Ref;
}

export const Title = ({
  textStyle = DEFAULT_STYLE,
  textColor,
  ...rest
}: TitleProps): ReactElement => {
  const key = useUniqueKey();
  const look = Text.useLook(textStyle, textColor);
  const size = theme.lineHeight(Theming.use(), look.size) + PADDING;
  const gridStyle = useGridEntry(
    { key, size, loc: "top", order: 10 },
    "LinePlot.Title",
  );
  return (
    <Flex.Box justify="center" align="center" style={gridStyle}>
      <Base.MaybeEditable {...rest} {...Text.usePageProps(look)} />
    </Flex.Box>
  );
};

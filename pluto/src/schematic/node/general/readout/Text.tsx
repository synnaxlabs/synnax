// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { Lens } from "@/schematic/lens";
import { Primitive as BasePrimitive } from "@/schematic/node/common/primitive";
import { Frame, type KindProps } from "@/schematic/node/general/readout/Frame";
import { Primitive } from "@/schematic/node/general/readout/primitive";
import { telem } from "@/telem/aether";
import { Readout } from "@/vis/readout";
import { StringValue } from "@/vis/stringValue";

/**
 * Text draws the latest sample of a string, JSON, or bytes channel in the middle of the
 * box, on the canvas. Text wider than the box starts at the left and fades out.
 */
export const Text = ({ position, ...rest }: KindProps): ReactElement => {
  const {
    nodeKey,
    config: {
      channel,
      stalenessTimeout,
      level,
      textColor,
      strokeColor,
      fillColor,
      inlineSize,
    },
  } = rest;
  const resolve = Color.useResolve();
  const t = Theming.use();
  const fill = resolve(fillColor);
  const faded = Lens.useFaded(nodeKey);
  const { ref, box } = BasePrimitive.useCanvasBox<HTMLDivElement>(position);
  const { stale, received } = StringValue.use({
    aetherKey: nodeKey,
    faded,
    box,
    justify: "center",
    telem: telem.streamChannelStringValue({ channel }),
    level,
    color: resolve(textColor) ?? theme.textOn(t, t.colors.gray.l11, fill),
    fill,
    stalenessTimeout,
    placeholder: Readout.PLACEHOLDER,
  });
  Lens.useReport(nodeKey, {
    reading: true,
    lost: Lens.isLost({ channel, stale, received, deleted: rest.deleted }),
  });
  return (
    <Frame
      {...rest}
      stale={stale}
      missing={!received}
      width={inlineSize ?? Primitive.DEFAULT_WIDTH}
      strokeColor={resolve(strokeColor)}
      fillColor={fill}
      contentRef={ref}
    />
  );
};

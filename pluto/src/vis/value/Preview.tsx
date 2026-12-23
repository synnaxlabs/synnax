// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/value/Preview.css";

import type { channel } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, location, TimeSpan, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { Canvas } from "@/vis/canvas";
import { Staleness } from "@/vis/staleness";
import { value } from "@/vis/value/aether";
import { sparklineSources, stringSource } from "@/vis/value/telem";
import { use } from "@/vis/value/use";

const TIME_SPAN = TimeSpan.minutes(2);

const MISSING_LABELS: Record<value.Missing, string> = {
  samples: "No data yet",
  // A sensor that is not connected can write NaN.
  numbers: "Only NaN in the last 2 min of data",
};

export interface PreviewProps {
  channel: channel.Key;
}

interface ContentProps extends PreviewProps {
  box: box.Box;
}

const Content = ({ channel, box: b }: ContentProps): ReactElement | null => {
  const theme = Theming.use();
  const { missing, received } = use({
    aetherKey: "value",
    box: b,
    telem: stringSource({ channel }),
    level: "h3",
    stalenessColor: Staleness.resolveColor(undefined, theme),
    location: location.TOP_LEFT,
    sparkline: sparklineSources({ channel, timeSpan: TIME_SPAN }),
    clip: true,
  });
  if (missing == null && !received) return null;
  return (
    <Text.Text
      level="small"
      color={9}
      className={CSS.cls(
        CSS.BE("value-preview", "label"),
        missing != null && CSS.BEM("value-preview", "label", "alone"),
      )}
    >
      {missing == null ? "Last 2 min of data" : MISSING_LABELS[missing]}
    </Text.Text>
  );
};

/**
 * Shows the newest value of a channel over a plot of its last 2 min of data. It fills
 * its parent, and draws on the {@link Canvas.Canvas} above it, which needs no WebGL.
 */
export const Preview = ({ channel }: PreviewProps): ReactElement => {
  const [{ path }, { region }, setState] = Aether.use({
    type: value.View.TYPE,
    schema: value.View.z,
    initialState: { region: box.ZERO },
  });
  const ref = Canvas.useRegion((region) => setState((s) => ({ ...s, region })));
  return (
    <div ref={ref} className={CSS.B("value-preview")}>
      <Aether.Composite path={path}>
        <Content channel={channel} box={box.construct(xy.ZERO, box.dims(region))} />
      </Aether.Composite>
    </div>
  );
};

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/readout/Preview.css";

import type { channel } from "@synnaxlabs/client";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, location, primitive, TimeSpan, xy } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { Synnax } from "@/synnax";
import { telem } from "@/telem/aether";
import { Text as PText } from "@/text";
import { Canvas } from "@/vis/canvas";
import { LatestSample } from "@/vis/latestSample";
import { readout } from "@/vis/readout/aether";
import { sparklineSources } from "@/vis/readout/telem";
import { useNumeric } from "@/vis/readout/useNumeric";

const TIME_SPAN = TimeSpan.minutes(2);

const GUTTER_VARIABLE = CSS.variable("readout-preview", "gutter");

const MISSING_LABELS: Record<readout.Missing, string> = {
  samples: "No data yet",
  // A sensor that is not connected can write NaN.
  numbers: "Only NaN in the last 2 min of data",
};

// The space at the sides of the text, over the line, and under the area that it fills.
// Preview.css places its labels in the last two.
const SIDE = 18;
const TOP = 48;
const BOTTOM = 26;

const regionOf = (b: box.Box): box.Box => {
  const { width, height } = box.dims(b);
  return box.construct(
    xy.translate(box.topLeft(b), { x: 0, y: TOP }),
    Math.max(0, width - SIDE),
    Math.max(0, height - TOP - BOTTOM),
  );
};

export interface PreviewProps {
  channel: channel.Key;
}

interface LabelsProps {
  /** How fresh the number is. */
  freshness: ReactNode;
  /** The times at the two ends of the line. */
  start: ReactNode;
  end: ReactNode;
  /** The space between the end of the line and the side of the text. */
  gutter: number;
}

const Labels = ({ freshness, start, end, gutter }: LabelsProps): ReactElement => (
  <>
    <Text.Text
      level="small"
      color={9}
      gap="tiny"
      className={CSS.BE("readout-preview", "freshness")}
    >
      {freshness}
    </Text.Text>
    <Text.Text
      level="small"
      color={9}
      justify="between"
      className={CSS.BE("readout-preview", "times")}
      style={{ [GUTTER_VARIABLE]: `${gutter}px` }}
    >
      <span>{start}</span>
      <span>{end}</span>
    </Text.Text>
  </>
);

type LiveProps = Pick<LabelsProps, "gutter">;

const Live = ({ gutter }: LiveProps): ReactElement => (
  <Labels
    freshness={
      <>
        <span className={CSS.BE("readout-preview", "dot")} />
        Live
      </>
    }
    start="2 min ago"
    end="Now"
    gutter={gutter}
  />
);

interface StoppedProps extends PreviewProps, LiveProps {}

const Stopped = ({ channel, gutter }: StoppedProps): ReactElement | null => {
  const last = LatestSample.use({ channel })?.time;
  // The age counts on the local clock, so the stamp moves by the measured skew.
  const { clockSkew } = Synnax.useConnectionStatus().details;
  if (last == null) return null;
  return (
    <Labels
      freshness={
        <>
          Last sample
          <Telem.Text.TimeSpanSince el="span" level="small" color={9} format="semantic">
            {last.add(clockSkew)}
          </Telem.Text.TimeSpanSince>
          ago
        </>
      }
      start={last.sub(TIME_SPAN).toString("time", "local")}
      end={last.toString("time", "local")}
      gutter={gutter}
    />
  );
};

interface ContentProps extends PreviewProps {
  box: box.Box;
}

const Content = ({ channel, box: b }: ContentProps): ReactElement | null => {
  const t = Theming.use();
  const size = theme.fontSize(t, "h3");
  const unitsProps = PText.usePageProps(readout.unitsLook(size));
  const middle = readout.middleOf({
    y: "top",
    height: box.height(b),
    footer: 0,
    fontHeight: size,
    digitHeight: size,
    base: t.sizes.base,
  });
  const { missing, received, stale, gutter, width, units } = useNumeric({
    aetherKey: "readout",
    box: b,
    telem: telem.streamChannelValue({ channel }),
    look: { size, weight: 400 },
    stalenessColor: t.colors.warning.m1,
    location: location.TOP_LEFT,
    side: SIDE,
    group: {},
    sparkline: {
      ...sparklineSources({ channel, timeSpan: TIME_SPAN }),
      region: regionOf(b),
      filled: true,
      marked: true,
    },
    clip: true,
  });
  if (missing != null)
    return (
      <Text.Text
        level="small"
        color={9}
        className={CSS.BE("readout-preview", "missing")}
      >
        {MISSING_LABELS[missing]}
      </Text.Text>
    );
  if (!received) return null;
  return (
    <>
      {primitive.isNonZero(units) && (
        <Text.Text
          {...unitsProps}
          color={9}
          className={CSS.BE("readout-preview", "units")}
          style={{ ...unitsProps.style, top: middle, left: width }}
        >
          {units}
        </Text.Text>
      )}
      {stale ? (
        <Stopped key={channel} channel={channel} gutter={gutter} />
      ) : (
        <Live gutter={gutter} />
      )}
    </>
  );
};

/**
 * Shows the newest value of a channel with its unit, and how fresh it is, over a plot
 * of its last 2 min of data that starts at its left edge. It fills its parent, and
 * draws on the {@link Canvas.Canvas} above it, which needs no WebGL.
 */
export const Preview = ({ channel }: PreviewProps): ReactElement => {
  const [{ path }, { region }, setState] = Aether.use({
    type: readout.View.TYPE,
    schema: readout.View.z,
    initialState: { region: box.ZERO },
  });
  const ref = Canvas.useRegion((region) => setState((s) => ({ ...s, region })));
  return (
    <div ref={ref} className={CSS.B("readout-preview")}>
      <Aether.Composite path={path}>
        <Content channel={channel} box={box.construct(xy.ZERO, box.dims(region))} />
      </Aether.Composite>
    </div>
  );
};

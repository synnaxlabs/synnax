// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, log } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { box, dynamicWindow, staticWindow, xy } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { Aether } from "@/aether";
import { LinePlot } from "@/lineplot";
import { Log } from "@/log";
import { table } from "@/table/aether";
import { telem } from "@/telem/aether";
import { diagram } from "@/vis/diagram/aether";
import { Readout } from "@/vis/readout";

import type { Case as CaseSpec, CaseName } from "./cases";
import {
  CANVAS,
  CONTEND_COLUMNS,
  CONTEND_LINES,
  CONTEND_PLOTS,
  LIVE_SPAN,
  TABLE_COLUMNS,
  TABLE_ROWS,
  VALUE_COLUMNS,
  VALUES,
  WEEK,
} from "./protocol";

// The Console's line plot, schematic, and table read their layout from records in a
// Core. The bench has no Core, so it mounts the parts that build the same kinds of
// worker components.

const PLOT_WIDTH = box.width(CANVAS);
const PLOT_HEIGHT = box.height(CANVAS);
const COLORS = ["#3774d0", "#e5484d", "#30a46c", "#f76b15", "#8e4ec6"];

// While resizing, the plot's width moves by one pixel on each animation frame, as when
// a user drags the edge of its pane, so each frame draws the plot again from the data
// it holds.
const useWidth = (resizing: boolean): number => {
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    if (!resizing) return;
    let frame = 0;
    const step = (): void => {
      setNarrow((n) => !n);
      frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [resizing]);
  return narrow ? PLOT_WIDTH - 1 : PLOT_WIDTH;
};

interface PlotProps {
  aetherKey: string;
  live: boolean;
  hover: boolean;
  width: number;
  height: number;
  keys: channel.Key[];
}

const Plot = ({
  aetherKey,
  live,
  hover,
  width,
  height,
  keys,
}: PlotProps): ReactElement => {
  const window = live ? dynamicWindow(LIVE_SPAN) : staticWindow(WEEK);
  return (
    <LinePlot.Frame aetherKey={aetherKey} style={{ width, height }}>
      <LinePlot.XAxis axisKey="x1" location="bottom" type="time">
        <LinePlot.YAxis axisKey="y1" location="left">
          {keys.map((key, i) => (
            <LinePlot.Line
              key={key}
              aetherKey={`line-${key}`}
              legendGroup="lines"
              color={COLORS[i % COLORS.length]}
              x={telem.channelData({ window, channel: key, time: true })}
              y={telem.channelData({ window, channel: key })}
            />
          ))}
        </LinePlot.YAxis>
      </LinePlot.XAxis>
      <LinePlot.Viewport>{hover && <LinePlot.Tooltip.Tooltip />}</LinePlot.Viewport>
    </LinePlot.Frame>
  );
};

// One plot that fills the canvas.
const Single = ({
  name,
  keys,
}: {
  name: CaseName;
  keys: channel.Key[];
}): ReactElement => {
  const width = useWidth(name === "resize");
  return (
    <Plot
      aetherKey="plot"
      live={name === "live"}
      hover={name === "hover"}
      width={width}
      height={PLOT_HEIGHT}
      keys={keys}
    />
  );
};

// Live plots that each draw their own lines, with a tooltip on the first, so a hover
// asks for the same frames as the data of every plot.
const Contend = ({ keys }: { keys: channel.Key[] }): ReactElement => (
  <Flex.Box x wrap gap={0}>
    {Array.from({ length: CONTEND_PLOTS }, (_, i) => (
      <Plot
        key={i}
        aetherKey={`plot-${i}`}
        live
        hover={i === 0}
        width={PLOT_WIDTH / CONTEND_COLUMNS}
        height={PLOT_HEIGHT / Math.ceil(CONTEND_PLOTS / CONTEND_COLUMNS)}
        keys={keys.slice(i * CONTEND_LINES, (i + 1) * CONTEND_LINES)}
      />
    ))}
  </Flex.Box>
);

interface ReadoutNodeProps {
  aetherKey: string;
  box: box.Box;
  telem: telem.NumberSourceSpec;
  cell: boolean;
}

const ReadoutNode = ({ aetherKey, box: b, telem: t, cell }: ReadoutNodeProps): null => {
  Readout.useNumeric({
    aetherKey,
    box: b,
    telem: t,
    look: { size: cell ? 14 : 13, weight: 400 },
    location: { x: "center", y: "center" },
    clip: cell,
    borderRadius: cell ? 2 : undefined,
  });
  return null;
};

interface Grid {
  count: number;
  columns: number;
}

const cellBox = ({ count, columns }: Grid, i: number): box.Box => {
  const rows = Math.ceil(count / columns);
  const width = box.width(CANVAS) / columns;
  const height = box.height(CANVAS) / rows;
  return box.construct(
    (i % columns) * width,
    Math.floor(i / columns) * height,
    width,
    height,
  );
};

// A schematic of values in which only the first changes: the rest show fixed numbers.
const Values = ({ keys }: { keys: channel.Key[] }): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: diagram.Diagram.TYPE,
    schema: diagram.diagramStateZ,
    initialState: { position: xy.ZERO, zoom: 1, region: CANVAS, visible: true },
  });
  const grid = { count: VALUES, columns: VALUE_COLUMNS };
  return (
    <Aether.Composite path={path}>
      {Array.from({ length: VALUES }, (_, i) => (
        <ReadoutNode
          key={i}
          aetherKey={`value-${i}`}
          box={cellBox(grid, i)}
          telem={
            i === 0
              ? telem.streamChannelValue({ channel: keys[0] })
              : telem.fixedNumber(i * 1.25)
          }
          cell={false}
        />
      ))}
    </Aether.Composite>
  );
};

// A table of value cells, each on its own live channel.
const Table = ({ keys }: { keys: channel.Key[] }): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: table.Table.TYPE,
    schema: table.Table.stateZ,
    initialState: { region: CANVAS, visible: true },
  });
  const grid = { count: TABLE_ROWS * TABLE_COLUMNS, columns: TABLE_COLUMNS };
  return (
    <Aether.Composite path={path}>
      {keys.map((key, i) => (
        <ReadoutNode
          key={key}
          aetherKey={`cell-${key}`}
          box={cellBox(grid, i)}
          telem={telem.streamChannelValue({ channel: key })}
          cell
        />
      ))}
    </Aether.Composite>
  );
};

const LOG_STYLE = { width: PLOT_WIDTH, height: PLOT_HEIGHT };

// A log of one live channel that follows its newest entry, as the Console's log does
// until a user scrolls up.
const LiveLog = ({ keys }: { keys: channel.Key[] }): ReactElement => (
  <Log.Base
    telem={Log.streamMultiChannelLog({ channels: [] })}
    channels={keys.map((key) => log.channelEntryZ.parse({ channel: key }))}
    style={LOG_STYLE}
  />
);

export interface CaseProps {
  spec: CaseSpec;
  keys: channel.Key[];
}

export const Case = ({ spec: { name }, keys }: CaseProps): ReactElement => {
  if (name === "values") return <Values keys={keys} />;
  if (name === "table") return <Table keys={keys} />;
  if (name === "contend") return <Contend keys={keys} />;
  if (name === "log") return <LiveLog keys={keys} />;
  return <Single name={name} keys={keys} />;
};

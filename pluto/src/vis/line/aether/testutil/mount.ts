// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type bounds,
  box,
  color,
  DataType,
  type MultiSeries,
  scale,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { Line, type LineProps, type State } from "@/vis/line/aether/line";
import { Host } from "@/vis/line/aether/testutil/host";
import { canvasTest } from "@/vis/render/testutil";

export type Data = [bounds.Bounds, MultiSeries];

export const PROPS: LineProps = {
  region: box.construct(0, 0, 800, 600),
  dataToDecimalScale: scale.XY.IDENTITY,
};

/** The time range of each series that values and stamps return. */
export const RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(100));

/** @returns a float32 series of the data on the clock. */
export const values = (data: number[], clock: number): Series =>
  new Series({
    data: new Float32Array(data),
    dataType: DataType.FLOAT32,
    timeRange: RANGE,
    clock,
  });

/** @returns a timestamp series of the seconds on the clock. */
export const stamps = (seconds: number[], clock: number): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    timeRange: RANGE,
    clock,
  });

/** A mounted line, and a way to change its state as main does. */
export interface Mounted {
  line: Line;
  /** Sets the fields of next on the line's state and keeps the others. */
  update: (next: Partial<State>) => void;
}

/** Mounts a red line of the x source against the y source on the GL context. */
export const mount = (
  x: telemTest.TestSource<Data>,
  y: telemTest.TestSource<Data>,
  gl: WebGL2RenderingContext = canvasTest.createGL().gl,
): Mounted => {
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = gl;
  recorder.resize(PROPS.region, 1);
  const h = renderAether(Host, {
    state: {},
    render: recorder,
    registry: { [Line.TYPE]: Line },
    children: {
      line: {
        type: Line.TYPE,
        state: {
          x: telemTest.seriesSourceSpec(x),
          y: telemTest.seriesSourceSpec(y),
          color: color.construct("#ff0000"),
        },
      },
    },
  });
  const line = h.child<Line>("line");
  const update = (next: Partial<State>): void =>
    h.setChildState("line", Line.TYPE, { ...line.state, ...next });
  return { line, update };
};

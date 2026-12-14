// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import {
  type Aggregation,
  type bounds,
  type color,
  type destructor,
  id,
  MultiSeries,
  observe,
  Series,
  TimeRange,
  type TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

import {
  type BooleanSourceSpec,
  type ColorSourceSpec,
  type Edge,
  type LookBack,
  type NumberSourceSpec,
  type Result,
  type SeriesSourceSpec,
  type Source,
  type StringSourceSpec,
  SUCCESS_STATUS,
  type Telem,
  type ValueProps,
} from "@/telem/aether/telem";
import { registerInstance, TEST_SOURCE_TYPE } from "@/telem/aether/testutil/factory";

const propsZ = z.object({ testId: z.string() });

export class TestSource<V> implements Source<V>, Telem {
  private readonly observer = new observe.Observer<void>();
  static readonly TYPE = TEST_SOURCE_TYPE;
  readonly id: string;
  status: status.Status = SUCCESS_STATUS;
  aggregation?: Aggregation;
  stamps?: boolean;
  edge?: Edge;
  end?: TimeStamp;
  appended?: number;
  stretches?: bigint[];
  time?: MultiSeries;
  /** The look-back that a value call serves when its props ask for one. */
  lookBack?: LookBack;
  private _value: V;
  private _destructor: destructor.Destructor;

  constructor(initialValue: V) {
    this.id = id.create();
    this._value = initialValue;
    this._destructor = registerInstance(this.id, this);
  }

  onChange(handler: observe.Handler<void>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  value(props?: ValueProps): Result<V> {
    const { status, aggregation, stamps, edge, end, appended, stretches, time } = this;
    return {
      data: this._value,
      status,
      aggregation,
      stamps,
      edge,
      end,
      appended,
      stretches,
      time,
      lookBack: props?.lookBack == null ? undefined : this.lookBack,
    };
  }

  setValue(v: V): void {
    this._value = v;
    this.observer.notify();
  }

  cleanup(): void {
    this._destructor();
  }

  // Takes the props of a spec for the same test source.
  update(props: unknown): boolean {
    return propsZ.parse(props).testId === this.id;
  }
}

export const source = <V>(initialValue: V): TestSource<V> =>
  new TestSource(initialValue);

export const booleanSourceSpec = (source: TestSource<boolean>): BooleanSourceSpec => ({
  type: TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "boolean",
});

export const numberSourceSpec = (source: TestSource<number>): NumberSourceSpec => ({
  type: TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "number",
});

export const stringSourceSpec = (source: TestSource<string>): StringSourceSpec => ({
  type: TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "string",
});

export const seriesSourceSpec = (
  source: TestSource<[bounds.Bounds, MultiSeries]>,
): SeriesSourceSpec => ({
  type: TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "series",
});

export const colorSourceSpec = (source: TestSource<color.Color>): ColorSourceSpec => ({
  type: TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "color",
});

/** @returns the spec of a test source that holds one float64 series of data. */
export const seriesSpec = (data: number[]): SeriesSourceSpec => {
  const s = new Series({
    data: new Float64Array(data),
    timeRange: new TimeRange(0, 1),
  });
  return seriesSourceSpec(
    source<[bounds.Bounds, MultiSeries]>([s.bounds, new MultiSeries([s])]),
  );
};

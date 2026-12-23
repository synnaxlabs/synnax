// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { lineplot } from "@/lineplot";

const RELATIVE: lineplot.XAxisKind = { type: "time", mode: "relative" };

describe("xAxisKindOf", () => {
  it("should plot against the values of a channel that is not a timestamp", () => {
    expect(lineplot.xAxisKindOf(DataType.FLOAT32, RELATIVE)).toEqual({
      type: "value",
    });
  });

  it("should keep the time mode for a timestamp channel", () => {
    expect(lineplot.xAxisKindOf(DataType.TIMESTAMP, RELATIVE)).toEqual(RELATIVE);
  });

  it("should keep the time mode for no channel", () => {
    expect(lineplot.xAxisKindOf(undefined, RELATIVE)).toEqual(RELATIVE);
  });

  it("should use absolute time when the previous kind is not time", () => {
    expect(lineplot.xAxisKindOf(DataType.TIMESTAMP, { type: "value" })).toEqual({
      type: "time",
      mode: "absolute",
    });
  });

  it("should use absolute time when there is no previous kind", () => {
    expect(lineplot.xAxisKindOf(undefined)).toEqual({
      type: "time",
      mode: "absolute",
    });
  });
});

describe("xChannelPayload", () => {
  it("should carry the channel and the kind of its data type", () => {
    expect(
      lineplot.xChannelPayload({ key: 12, dataType: DataType.INT64 }, RELATIVE),
    ).toEqual({ channel: 12, kind: { type: "value" } });
  });

  it("should carry no channel and keep the time mode", () => {
    expect(lineplot.xChannelPayload(undefined, RELATIVE)).toEqual({
      channel: undefined,
      kind: RELATIVE,
    });
  });
});

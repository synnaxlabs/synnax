// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { telem } from "@/telem/aether";
import { renderHook } from "@/testutil";
import { Gauge } from "@/vis/gauge";
import { gauge } from "@/vis/gauge/aether";
import { Scale } from "@/vis/scale";
import { scale } from "@/vis/scale/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { StringValue } from "@/vis/stringValue";
import { stringValue } from "@/vis/stringValue/aether";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

const PROPS = { aetherKey: "a", box: box.ZERO };
const NUMBER = telem.streamChannelValue({ channel: 0 });
const GAUGE: Gauge.UseProps = {
  aetherKey: "a",
  position: xy.ZERO,
  track: { variant: "round", shape: "two_thirds" },
  size: "medium",
  scale: { bands: [], smooth: false },
  telem: NUMBER,
};

const REGISTRY = {
  ...stalenessTest.createRegistry(gauge.Gauge.TYPE, gauge.Gauge.z),
  ...stalenessTest.createRegistry(scale.Scale.TYPE, scale.Scale.z),
  ...stalenessTest.createRegistry(stringValue.StringValue.TYPE, stringValue.stateZ),
  ...stalenessTest.createRegistry(value.Value.TYPE, value.Value.z),
};

describe("staleness", () => {
  it.each([
    ["gauge", () => Gauge.use(GAUGE)],
    ["scale", () => Scale.use({ ...PROPS, outline: "" })],
    ["string value", () => StringValue.use(PROPS)],
    ["value", () => Value.use({ ...PROPS, telem: NUMBER })],
  ])("should be what the worker of a %s reports", async (_, useStale) => {
    const { result } = renderHook<{ stale: boolean }, unknown>(useStale, {
      registry: REGISTRY,
    });
    await waitFor(() => expect(result.current.stale).toBe(true));
  });
});

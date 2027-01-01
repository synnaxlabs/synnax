// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient, testCoreAddress } from "@synnaxlabs/client/testutil";
import { id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { sineTelemetry } from "@/fixtures";

describe("sineTelemetry", () => {
  it("should write a minute of history before the live data", async () => {
    const client = createTestClient();
    const start = TimeStamp.now().sub(TimeSpan.seconds(60));
    const fixture = await sineTelemetry({ prefix: id.create(), ...testCoreAddress() });
    await fixture.stop();
    const range = new TimeRange(start, TimeStamp.now());
    // A minute holds 1500 samples, and the live data of a spec adds far fewer.
    for (const name of fixture.channels)
      expect((await client.read(range, name)).length).toBeGreaterThanOrEqual(1500);
  });

  it("should keep the history of channels that already hold data", async () => {
    const client = createTestClient();
    const prefix = id.create();
    const first = await sineTelemetry({ prefix, ...testCoreAddress() });
    await first.stop();
    const past = TimeStamp.now().spanRange(TimeSpan.seconds(-90));
    const before = (await client.read(past, first.channels[0])).length;
    const second = await sineTelemetry({ prefix, ...testCoreAddress() });
    await second.stop();
    expect((await client.read(past, first.channels[0])).length).toEqual(before);
  });
});

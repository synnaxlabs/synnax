// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { testCoreAddress } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { expect, it } from "vitest";

import { connect, echoValve } from "@/fixtures";
import { send } from "@/fixtures/testutil";

it("should mirror each command of the valve onto its state", async () => {
  const client = connect(testCoreAddress());
  const valve = await echoValve({ name: id.create(), ...testCoreAddress() });
  const streamer = await client.openStreamer([valve.state]);
  try {
    await send(client, { [valve.command]: 1 });
    let state = 0;
    while (state === 0) state = Number((await streamer.read()).at(-1)[valve.state]);
    expect(state).toEqual(1);
  } finally {
    streamer.close();
    await valve.stop();
    await client.close();
  }
});

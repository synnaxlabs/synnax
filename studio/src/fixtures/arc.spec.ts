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

import { connect, runArc } from "@/fixtures";
import { send } from "@/fixtures/testutil";

it("should run an Arc program on the Core", async () => {
  const client = connect(testCoreAddress());
  const [input, output] = await client.channels.create([
    { name: `in_${id.create()}`, dataType: "float32" },
    { name: `out_${id.create()}`, dataType: "float32" },
  ]);
  const arc = await runArc({
    name: id.create(),
    text: `${input.name} -> ${output.name}`,
    ...testCoreAddress(),
  });
  const streamer = await client.openStreamer([output.key]);
  try {
    await send(client, { [input.name]: 12 });
    expect((await streamer.read()).get(output.key).at(-1)).toEqual(12);
  } finally {
    streamer.close();
    await arc.stop();
    await client.close();
  }
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer } from "node:net";

import { type Synnax, TimeStamp } from "@synnaxlabs/client";

/** Sends a value to each channel live, as a button in the Console does. */
export const send = async (
  client: Synnax,
  values: Record<string, number>,
): Promise<void> => {
  const time = TimeStamp.now();
  const writer = await client.openWriter({
    start: time,
    channels: Object.keys(values),
  });
  await writer.write({ time, ...values });
  await writer.close();
};

/** freePort returns a port that nothing listens on. */
export const freePort = async (): Promise<number> =>
  await new Promise((resolve, reject) => {
    const server = createServer();
    server.once("error", reject);
    server.listen(0, () => {
      const address = server.address();
      server.close(() => {
        if (address == null || typeof address === "string")
          reject(new Error("the server has no port"));
        else resolve(address.port);
      });
    });
  });

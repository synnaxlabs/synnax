// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Synnax } from "@synnaxlabs/client";
import { Unreachable } from "@synnaxlabs/freighter";

// Throws unless a request to the closed port fails with Unreachable.
export const checkUnreachable = async (port) => {
  const client = new Synnax({
    host: "127.0.0.1",
    port,
    username: "synnax",
    password: "seldon",
    insecure: true,
    retry: { maxRetries: 0 },
  });
  try {
    const err = await client.channels.retrieve({ limit: 1 }).then(
      () => new Error("The request to a closed port succeeded"),
      (e) => e,
    );
    if (!Unreachable.matches(err))
      throw new Error(`The request failed with ${err}, not Unreachable`, {
        cause: err,
      });
  } finally {
    await client.close();
  }
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { sift } from "@/sift";
import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("sift.environment", () => {
  it.each([sift.environment.SET_CHANNEL_NAME, sift.environment.DELETE_CHANNEL_NAME])(
    "should name a change channel that the Core publishes: %s",
    async (name) => {
      const ch = await client.channels.retrieve(name);
      expect(ch.name).toEqual(name);
    },
  );
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { rack } from "@/rack";

describe("payloadZ", () => {
  it("should drop an integration that the client does not know", () => {
    const r = rack.payloadZ.parse({
      key: 1,
      name: "rack",
      integrations: ["ni", "future"],
      role: "6f1b8f4e-0d1a-4e5f-9a3b-2c7d8e9f0a1b",
    });
    expect(r.integrations).toEqual(["ni"]);
  });
});

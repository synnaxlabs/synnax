// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Address } from "@/platform/address";

describe("Address.isLoopback", () => {
  it.each(["localhost", "app.localhost", "127.0.0.1", "127.4.3.2", "::1", "[::1]"])(
    "should find that %s is a loopback address",
    (host) => expect(Address.isLoopback(host)).toBe(true),
  );

  it.each(["core.example.com", "10.0.0.4", "localhost.example.com", "1270.0.0.1"])(
    "should find that %s is not a loopback address",
    (host) => expect(Address.isLoopback(host)).toBe(false),
  );
});

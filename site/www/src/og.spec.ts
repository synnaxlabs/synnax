// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DEFAULT_IMAGE } from "@synnaxlabs/site-common/shareImage";
import { describe, expect, it } from "vitest";

import { GET } from "@/pages/og.jpg";

import config from "../astro.config";

const MAX_BYTES = 300_000;

describe("og.jpg", () => {
  it("should respond with a small JPEG", async () => {
    const response = await GET();
    expect(response.headers.get("Content-Type")).toBe("image/jpeg");
    const bytes = new Uint8Array(await response.arrayBuffer());
    expect([...bytes.slice(0, 3)]).toEqual([0xff, 0xd8, 0xff]);
    expect(bytes.byteLength).toBeLessThan(MAX_BYTES);
  });

  it("should sit at the address that every site names", () => {
    expect(DEFAULT_IMAGE).toBe(new URL("/og.jpg", config.site).href);
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { batch } from "@/batch";

describe("batch.Client", () => {
  it("should roll back the cache writes before one that throws, and send nothing", async () => {
    const send = vi.fn();
    const rollback = vi.fn();
    const client = new batch.Client({ send, use: vi.fn() });
    await expect(
      client.send([
        { endpoint: "/a", payload: {}, apply: () => rollback },
        {
          endpoint: "/b",
          payload: {},
          apply: () => {
            throw new Error("cannot apply");
          },
        },
      ]),
    ).rejects.toThrow(new Error("cannot apply"));
    expect(rollback).toHaveBeenCalledOnce();
    expect(send).not.toHaveBeenCalled();
  });

  it("should write every response after the commit when one write throws", async () => {
    const send = vi.fn();
    send.mockResolvedValue({ responses: [{ a: 1 }, { b: 2 }] });
    const written = vi.fn();
    const client = new batch.Client({ send, use: vi.fn() });
    await expect(
      client.send([
        {
          endpoint: "/a",
          payload: {},
          applyResponse: () => {
            throw new Error("bad response");
          },
        },
        { endpoint: "/b", payload: {}, applyResponse: written },
      ]),
    ).rejects.toThrow(new Error("bad response"));
    expect(written).toHaveBeenCalledWith({ b: 2 });
  });
});

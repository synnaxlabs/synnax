// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { NotFoundError } from "@/index";
import { task } from "@/task";

describe("sendRefit", () => {
  it("should send nothing when the lookup leaves out a channel", async () => {
    const send = vi.fn();
    await expect(
      task.sendRefit(
        { send, use: vi.fn() },
        { lookUpChannels: async () => [] },
        "/device/replace",
        "old",
        "new",
        { ports: [{ channel: "pressure", port: 1 }] },
      ),
    ).rejects.toThrow(new NotFoundError("Channel pressure not found"));
    expect(send).not.toHaveBeenCalled();
  });
});

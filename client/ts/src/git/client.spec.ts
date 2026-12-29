// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { git } from "@/git";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

describe("git.Client", () => {
  // The test Core has no Git host, so this spec answers the request.
  describe("push", () => {
    it.each<git.remote.Push>([
      { type: "up_to_date" },
      { type: "pushed", commit: "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e" },
      {
        type: "conflict",
        branch: "synnax/3b4fcf4924",
        files: ["channels/pumps.json"],
      },
      {
        type: "refused",
        branch: "synnax/3b4fcf4924",
        pullRequestUrl: "https://github.com/fridge/rig/pull/new/synnax/3b4fcf4924",
        message: "GH006: Protected branch.",
      },
    ])("should return a push of type $type", async (push) => {
      const cache = new query.Cache({ openStreamer: async () => new PushStreamer() });
      onTestFinished(async () => await cache.close());
      const send = vi
        .fn()
        .mockImplementation(async (_target, _req, _reqZ, resZ: z.ZodType) =>
          resZ.parse({ push }),
        );
      const client = new git.Client({ unary: { send, use: vi.fn() }, cache });
      expect(await client.push()).toEqual(push);
      expect(send.mock.calls[0][0]).toBe("/git/push");
    });
  });
});

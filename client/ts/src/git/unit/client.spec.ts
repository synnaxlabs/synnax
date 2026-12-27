// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { framer } from "@/framer";
import { git } from "@/git";
import { query } from "@/query";
import { createTestClient } from "@/testutil";
import { PushStreamer } from "@/testutil/streamer";

const PROJECT = uuid.create();

const behind = (commits: number): git.unit.Unit[] => [
  { state: { type: "current" } },
  { project: PROJECT, state: { type: "behind", commits } },
];

describe("git.unit.Client", () => {
  it("should return no unit from a Core that follows no branch", async () => {
    expect(await createTestClient().git.units.retrieve()).toEqual([]);
  });

  // No route of the Core stores a commit yet, so these specs answer the requests.
  describe("units", () => {
    const createUnits = (units: git.unit.Unit[]) => {
      const streamer = new PushStreamer();
      const cache = new query.Cache({ openStreamer: async () => streamer });
      onTestFinished(async () => await cache.close());
      const send = vi.fn(async () => ({ units }));
      const client = new git.unit.Client({ unary: { send, use: vi.fn() }, cache });
      return { client, send, streamer };
    };

    it("should return the Global tier with no project", async () => {
      const { client } = createUnits(behind(2));
      expect(await client.retrieve()).toEqual(behind(2));
    });

    it("should read the list again when the Core says that it changed", async () => {
      const { client, send, streamer } = createUnits(behind(2));
      const handler = vi.fn();
      const live = client.watch();
      onTestFinished(live.onChange(handler));
      await client.retrieve();
      send.mockResolvedValue({ units: behind(3) });
      streamer.push(
        new framer.Frame({
          [git.unit.SET_CHANNEL_NAME]: new Series({ data: ["units"] }),
        }),
      );
      await expect.poll(() => live.getCached()).toEqual(behind(3));
      expect(handler).toHaveBeenLastCalledWith(behind(3));
    });
  });
});

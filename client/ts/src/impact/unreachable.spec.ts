// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { TimeSpan, url } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { channel } from "@/channel";
import { impact } from "@/impact";
import { Transport } from "@/transport";

const deleteOf = (...keys: channel.Key[]): impact.Change => impact.deleteChannels(keys);

describe("impact over an unreachable Core", () => {
  /** Returns a client whose transport points at a port that nothing listens on. */
  const createUnreachable = (onRetry: (e: Error) => void) => {
    const transport = new Transport({
      // No server gets port 2 when it listens on port 0, so nothing takes it.
      url: new url.URL({ host: "127.0.0.1", port: 2 }),
      insecure: true,
      retry: { baseInterval: TimeSpan.milliseconds(1), maxRetries: 2 },
      onRetry,
    });
    return new impact.Client({
      unary: transport.unary,
      unaryNoRetry: transport.unaryNoRetry,
      file: transport.file,
    });
  };

  it("Should make one attempt for an apply and reject", async () => {
    const onRetry = vi.fn();
    const unreachable = createUnreachable(onRetry);
    await expect(unreachable.apply(deleteOf(1))).rejects.toThrow(Unreachable);
    expect(onRetry).not.toHaveBeenCalled();
  });

  it("Should retry a plan before it rejects", async () => {
    const onRetry = vi.fn();
    const unreachable = createUnreachable(onRetry);
    await expect(unreachable.plan(deleteOf(1))).rejects.toThrow(Unreachable);
    expect(onRetry).toHaveBeenCalledTimes(2);
  });
});

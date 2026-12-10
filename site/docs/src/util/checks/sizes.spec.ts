// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import type { Context } from "@/util/checks/check";
import { sizes } from "@/util/checks/sizes";

const SRC = "https://synnax.nyc3.cdn.digitaloceanspaces.com/docs/shot-light.webp";

const run = async (
  measure: (url: string) => Promise<{ width: number; height: number }>,
): Promise<{ reports: string[]; warnings: string[] }> => {
  const reports: string[] = [];
  const warnings: string[] = [];
  const ctx = {
    warn: (message: string) => warnings.push(message),
  } as unknown as Context;
  await sizes({ [SRC]: { width: 1600, height: 900 } }, measure).finish?.(
    ctx,
    (message) => reports.push(message),
    vi.fn(),
  );
  return { reports, warnings };
};

describe("sizes", () => {
  it("should pass an image at its recorded size", async () => {
    expect(await run(async () => ({ width: 1600, height: 900 }))).toEqual({
      reports: [],
      warnings: [],
    });
  });

  it("should fail an image whose size changed at the same SRC", async () => {
    const { reports } = await run(async () => ({ width: 1600, height: 1000 }));
    expect(reports).toEqual([
      `${SRC} is 1600x1000, not its recorded 1600x900: ` +
        `run pnpm --filter @synnaxlabs/site-common image-sizes ${SRC}`,
    ]);
  });

  it("should warn about an image it cannot measure", async () => {
    const { reports, warnings } = await run(async () => {
      throw new Error("offline");
    });
    expect(reports).toEqual([]);
    expect(warnings).toEqual([`cannot measure ${SRC}: Error: offline`]);
  });
});

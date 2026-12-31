// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scale } from "@/platform/scale";
import { createScale } from "@/platform/scale/testutil";
import { renderHookWithConsole } from "@/testutil";

const client = createTestClient();

describe("useRedeployTooltip", () => {
  it.each([
    [true, "This task or its device changed since deploy. Redeploy to apply."],
    [false, "This task changed since deploy. Redeploy to apply."],
  ])(
    "should name no scale for a task with none when deploysDevice is %s",
    async (deploysDevice, want) => {
      const { result } = await renderHookWithConsole(
        () => Scale.useRedeployTooltip([], { deploysDevice }),
        { client: null },
      );
      expect(result.current).toBe(want);
    },
  );

  it("should name the scale of a task whose inputs share one", async () => {
    const s = await createScale(client);
    const { result } = await renderHookWithConsole(
      () => Scale.useRedeployTooltip([s.key, s.key], { deploysDevice: true }),
      { client },
    );
    await waitFor(() =>
      expect(result.current).toBe(
        `This task, its device, or the scale ${s.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name no scale for a task with several", async () => {
    const a = await createScale(client);
    const b = await createScale(client);
    const { result } = await renderHookWithConsole(
      () => Scale.useRedeployTooltip([a.key, b.key], { deploysDevice: true }),
      { client },
    );
    expect(result.current).toBe(
      "This task, its device, or a scale it uses changed since deploy. Redeploy to apply.",
    );
  });
});

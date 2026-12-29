// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";
import { createScale } from "@/platform/scale/testutil";
import { renderHookWithConsole } from "@/testutil";

const client = createTestClient();

const createICD = async () =>
  await client.icds.create({ name: uniqueName("icd"), messages: [] });

describe("useRedeployTooltip", () => {
  it("should name an ICD that the task uses twice once", async () => {
    const ic = await createICD();
    const { result } = await renderHookWithConsole(
      () => ICD.useRedeployTooltip([ic.key, ic.key]),
      { client },
    );
    await waitFor(() =>
      expect(result.current).toBe(
        `This task or the ICD ${ic.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name each ICD that the task uses, in the order of the task", async () => {
    const first = await createICD();
    const second = await createICD();
    const { result } = await renderHookWithConsole(
      () => ICD.useRedeployTooltip([second.key, first.key]),
      { client },
    );
    await waitFor(() =>
      expect(result.current).toBe(
        `This task or the ICDs ${second.name} and ${first.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name the device of a task that deploys it", async () => {
    const ic = await createICD();
    const { result } = await renderHookWithConsole(
      () => ICD.useRedeployTooltip([ic.key], { deploysDevice: true }),
      { client },
    );
    await waitFor(() =>
      expect(result.current).toBe(
        `This task, its device, or the ICD ${ic.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name a scale that the task reads a field through", async () => {
    const ic = await createICD();
    const s = await createScale(client);
    const { result } = await renderHookWithConsole(
      () => ICD.useRedeployTooltip([ic.key], { deploysDevice: true, scales: [s.key] }),
      { client },
    );
    await waitFor(() =>
      expect(result.current).toBe(
        `This task, its device, the ICD ${ic.name}, or the scale ${s.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it.each([
    {
      deploysDevice: true,
      want: "This task or its device changed since deploy. Redeploy to apply.",
    },
    { deploysDevice: false, want: undefined },
  ])(
    "should return $want for a task with no ICD when deploysDevice is $deploysDevice",
    async ({ deploysDevice, want }) => {
      const { result } = await renderHookWithConsole(
        () => ICD.useRedeployTooltip([], { deploysDevice }),
        { client: null },
      );
      expect(result.current).toBe(want);
    },
  );
});

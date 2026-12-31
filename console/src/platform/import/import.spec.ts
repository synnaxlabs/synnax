// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { act, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Import } from "@/platform/import";
import { Session } from "@/session";
import { interceptFilePicker, renderHookWithConsole } from "@/testutil";

afterEach(() => {
  vi.restoreAllMocks();
});

const useHarness = () => ({
  run: Import.use(),
  statuses: Status.useNotifications().statuses,
});

describe("use", () => {
  it("does nothing when the file picker is cancelled", async () => {
    const picker = interceptFilePicker();
    const { result } = await renderHookWithConsole(useHarness, {
      client: createTestClient(),
      preloadedState: {
        project: { ...Session.Project.ZERO_SLICE_STATE, selected: "project-1" },
      },
    });
    act(() => result.current.run());
    await waitFor(() => expect(picker.lastInput()).toBeDefined());
    picker.cancel();
    await act(async () => {});
    expect(result.current.statuses).toHaveLength(0);
  });
});

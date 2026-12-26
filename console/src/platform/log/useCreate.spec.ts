// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Log } from "@/platform/log";
import {
  createProject,
  createProjectHarness,
  describeUseCreate,
} from "@/platform/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";

const client: Synnax = createTestClient();

describeUseCreate("log useCreate", {
  useCreate: Log.useCreate,
  retrieve: async (client, key) => await client.logs.retrieve(key),
  resourceID: log.resourceID,
  defaultName: "Log",
  selectsProject: true,
});

describe("log useCreate timestamp precision", () => {
  it("should show milliseconds in a new log, unless the caller sets a precision", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => Log.useCreate(), { wrapper: harness.wrapper });
    const byDefault = uuid.create();
    const given = uuid.create();
    await act(async () => {
      result.current({ key: byDefault });
      result.current({ key: given, timestampPrecision: 0 });
    });
    const precisionOf = async (key: string) =>
      (await client.logs.retrieve(key)).timestampPrecision;
    await waitFor(async () => {
      expect(await precisionOf(byDefault)).toBe(3);
      expect(await precisionOf(given)).toBe(0);
    });
  });
});

describe("log useCreate session seeding", () => {
  it("seeds the log session state for the created key", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => Log.useCreate(), { wrapper: harness.wrapper });
    const key = uuid.create();
    await act(async () => {
      result.current({ key, name: "Seeded" });
    });
    await waitFor(() =>
      expect(
        documentIn(harness.store.getState()[Session.Log.SLICE_NAME], key),
      ).toBeDefined(),
    );
  });
});

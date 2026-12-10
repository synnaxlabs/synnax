// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { Schematic } from "@/platform/schematic";
import {
  createProject,
  createProjectHarness,
  describeUseCreate,
} from "@/platform/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";

const client: Synnax = createTestClient();

describeUseCreate("schematic useCreate", {
  useCreate: Schematic.useCreate,
  retrieve: async (client, key) => await client.schematics.retrieve(key),
  resourceID: schematic.resourceID,
  defaultName: "Schematic",
  selectsProject: true,
});

describe("schematic useCreate session seeding", () => {
  it("seeds the schematic session state with editable=true", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const { result } = renderHook(() => Schematic.useCreate(), {
      wrapper: harness.wrapper,
    });
    const key = uuid.create();
    await act(async () => {
      result.current({ key, name: "Editable" });
    });
    await waitFor(() =>
      expect(
        documentIn(harness.store.getState()[Session.Schematic.SLICE_NAME], key)
          ?.editable,
      ).toBe(true),
    );
  });
});

describe("schematic useCreate analytics", () => {
  it("reports the schematic it created", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const analytics = createTestSink();
    const { result } = renderHook(() => Schematic.useCreate(), {
      wrapper: wrapWithSink(harness.wrapper, analytics),
    });
    await act(async () => {
      result.current({ key: uuid.create(), name: "Reported" });
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("schematic_created", {}),
    );
  });
});

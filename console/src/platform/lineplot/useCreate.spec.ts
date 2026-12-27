// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { LinePlot } from "@/platform/lineplot";
import {
  createProject,
  createProjectHarness,
  describeUseCreate,
} from "@/platform/testutil";

const client: Synnax = createTestClient();

describeUseCreate("lineplot useCreate", {
  useCreate: LinePlot.useCreate,
  retrieve: async (client, key) => await client.linePlots.retrieve(key),
  resourceID: lineplot.resourceID,
  defaultName: "Line plot",
});

describe("lineplot useCreate analytics", () => {
  it("reports the line plot it created", async () => {
    const harness = await createProjectHarness(client, await createProject(client));
    const analytics = createTestSink();
    const { result } = renderHook(() => LinePlot.useCreate(), {
      wrapper: wrapWithSink(harness.wrapper, analytics),
    });
    await act(async () => {
      result.current({ key: uuid.create(), name: "Reported" });
    });
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("plot_created", {}),
    );
  });
});

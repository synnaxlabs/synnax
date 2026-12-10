// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot, type project, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { LinePlot } from "@/platform/lineplot";
import {
  createProject,
  createProjectHarness,
  describeUseCreate,
  type ProjectHarness,
} from "@/platform/testutil";
import { Session } from "@/session";

const client: Synnax = createTestClient();

const renderCreate = (
  harness: ProjectHarness,
  props: Parameters<typeof LinePlot.useCreate>[0] = {},
) => renderHook(() => LinePlot.useCreate(props), { wrapper: harness.wrapper });

const expectProject = async (key: lineplot.Key, projectKey: project.Key) =>
  await waitFor(async () => {
    expect((await client.lineplots.retrieve({ key })).project).toEqual(projectKey);
  });

describeUseCreate("lineplot useCreate", {
  useCreate: LinePlot.useCreate,
  retrieve: async (client, key) => await client.lineplots.retrieve(key),
  resourceID: lineplot.resourceID,
  defaultName: "Line plot",
  selectsProject: false,
});

describe("lineplot useCreate", () => {
  let projectA: project.Project;
  let projectB: project.Project;

  beforeEach(async () => {
    projectA = await createProject(client);
    projectB = await createProject(client);
  });

  describe("project resolution", () => {
    it("prefers the prop project over the active project", async () => {
      const harness = await createProjectHarness(client, projectA);
      const { result } = renderCreate(harness, { project: projectB.key });
      const key = uuid.create();
      await act(async () => {
        result.current({ key, name: "ProvidedProject" });
      });
      await expectProject(key, projectB.key);
    });

    it("falls back to the active project when no prop is given", async () => {
      const harness = await createProjectHarness(client, projectA);
      const { result } = renderCreate(harness);
      const key = uuid.create();
      await act(async () => {
        result.current({ key, name: "ActiveProject" });
      });
      await expectProject(key, projectA.key);
    });

    it("does not change the active project when creating in another one", async () => {
      const harness = await createProjectHarness(client, projectA);
      const { result } = renderCreate(harness, { project: projectB.key });
      const key = uuid.create();
      await act(async () => {
        result.current({ key, name: "OtherProject" });
      });
      await expectProject(key, projectB.key);
      expect(Session.Project.selectSelected(harness.store.getState())).toEqual(
        projectA.key,
      );
    });
  });

  describe("analytics", () => {
    it("reports the line plot it created", async () => {
      const harness = await createProjectHarness(client, projectA);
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
});

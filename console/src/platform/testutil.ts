// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, type Synnax, UnexpectedError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { id, uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { Session } from "@/session";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

/** Creates a project with a name that is unique to the call. */
export const createProject = async (client: Synnax): Promise<project.Project> =>
  await client.projects.create({ name: `proj_${id.create().replace(/-/g, "_")}` });

/** The wrapper and store that {@link createProjectHarness} returns. */
export type ProjectHarness = Awaited<ReturnType<typeof createConsoleWrapper>>;

/** Builds a Console wrapper whose session has `activeProject` selected, if given. */
export const createProjectHarness = async (
  client: Synnax,
  activeProject?: project.Project,
): Promise<ProjectHarness> =>
  await createConsoleWrapper({
    client,
    preloadedState: {
      [Session.Project.SLICE_NAME]: {
        ...Session.Project.ZERO_SLICE_STATE,
        selected: activeProject?.key,
      },
    },
  });

/** The hook that creates a resource in a project and opens a tab for it. */
type UseCreate = (props?: {
  project?: project.Key;
}) => (params?: { key?: string; name?: string }) => void;

export interface UseCreateSuiteConfig {
  /** The hook under test. */
  useCreate: UseCreate;
  /** Retrieves the created resource from the Core. */
  retrieve: (client: Synnax, key: string) => Promise<{ key: string; name: string }>;
  /** Returns the ID of the resource with the key, whose type the opened tab holds. */
  resourceID: (key: string) => { type: string };
  /** The name of a resource that the hook creates with no name. */
  defaultName: string;
  /**
   * Whether the hook selects the project it creates the resource in. When true, the
   * suite also tests which project the hook selects.
   */
  selectsProject: boolean;
}

/** Tests the behavior that every `useCreate` hook of a project resource shares. */
export const describeUseCreate = (
  name: string,
  {
    useCreate,
    retrieve,
    resourceID,
    defaultName,
    selectsProject,
  }: UseCreateSuiteConfig,
): void => {
  const client = createTestClient();
  const renderCreate = (
    harness: ProjectHarness,
    props: Parameters<UseCreate>[0] = {},
  ) => {
    const useRendered = () => useCreate(props);
    return renderHook(useRendered, { wrapper: harness.wrapper });
  };

  describe(name, () => {
    let projectA: project.Project;
    let projectB: project.Project;

    beforeEach(async () => {
      projectA = await createProject(client);
      projectB = await createProject(client);
    });

    if (selectsProject)
      describe("project resolution", () => {
        it("prefers the prop project over the active project", async () => {
          const harness = await createProjectHarness(client, projectA);
          const { result } = renderCreate(harness, { project: projectB.key });
          const key = uuid.create();
          await act(async () => {
            result.current({ key, name: "ProvidedProject" });
          });
          await waitFor(async () =>
            expect((await retrieve(client, key)).name).toEqual("ProvidedProject"),
          );
          expect(Session.Project.selectSelected(harness.store.getState())).toEqual(
            projectB.key,
          );
        });

        it("falls back to the active project when no prop is given", async () => {
          const harness = await createProjectHarness(client, projectA);
          const { result } = renderCreate(harness);
          const key = uuid.create();
          await act(async () => {
            result.current({ key, name: "ActiveProject" });
          });
          await waitFor(async () =>
            expect((await retrieve(client, key)).name).toEqual("ActiveProject"),
          );
          expect(Session.Project.selectSelected(harness.store.getState())).toEqual(
            projectA.key,
          );
        });

        it("does not flip the active project when created in the active one", async () => {
          const harness = await createProjectHarness(client, projectA);
          const beforeActive = Session.Project.selectSelected(harness.store.getState());
          const { result } = renderCreate(harness, { project: projectA.key });
          const key = uuid.create();
          await act(async () => {
            result.current({ key, name: "SameProject" });
          });
          await waitFor(async () => await retrieve(client, key));
          expect(Session.Project.selectSelected(harness.store.getState())).toBe(
            beforeActive,
          );
        });
      });

    describe("init defaults", () => {
      it(`defaults the name to '${defaultName}' when init omits one`, async () => {
        const harness = await createProjectHarness(client, projectA);
        const { result } = renderCreate(harness);
        const key = uuid.create();
        await act(async () => {
          result.current({ key });
        });
        await waitFor(async () =>
          expect((await retrieve(client, key)).name).toEqual(defaultName),
        );
      });

      it("uses the caller-provided key for the server resource", async () => {
        const harness = await createProjectHarness(client, projectA);
        const { result } = renderCreate(harness);
        const callerKey = uuid.create();
        await act(async () => {
          result.current({ key: callerKey, name: "WithKey" });
        });
        const retrieved = await waitFor(async () => await retrieve(client, callerKey));
        expect(retrieved.key).toEqual(callerKey);
        expect(retrieved.name).toEqual("WithKey");
      });
    });

    describe("without a project", () => {
      it("throws when neither a prop nor an active project is available", async () => {
        const harness = await createProjectHarness(client);
        const { result } = renderCreate(harness);
        expect(() => result.current({ key: uuid.create() })).toThrow(UnexpectedError);
      });
    });

    describe("tab management", () => {
      it("opens a resource tab for the created resource", async () => {
        const harness = await createProjectHarness(client, projectA);
        const { result } = renderCreate(harness);
        const key = uuid.create();
        await act(async () => {
          result.current({ key, name: "Opened" });
        });
        const tab = await resolveFocusedTab(
          harness.store,
          client,
          (t) => t.variant === "resource" && t.resource.key === key,
        );
        if (tab.variant !== "resource") throw new Error("expected a resource tab");
        expect(tab.resource.type).toEqual(resourceID(key).type);
      });

      it("places no tab when the Core refuses the create", async () => {
        const harness = await createProjectHarness(client, projectA);
        const useRefused = () => ({
          create: useCreate({ project: uuid.create() }),
          statuses: Status.useNotifications().statuses,
        });
        const { result } = renderHook(useRefused, { wrapper: harness.wrapper });
        await act(async () => {
          result.current.create({ key: uuid.create(), name: "Refused" });
        });
        await waitFor(() =>
          expect(result.current.statuses).toContainEqual(
            expect.objectContaining({ variant: "error" }),
          ),
        );
        expect(Session.Panel.selectSelected(harness.store.getState())).toBeUndefined();
      });
    });
  });
};

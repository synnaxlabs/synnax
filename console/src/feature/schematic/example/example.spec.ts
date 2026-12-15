// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

import { access, project, schematic, user } from "@synnaxlabs/client";
import {
  createTestClientWithPolicy,
  RoleClients,
  type TestPolicy,
} from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { Schematic as PSchematic } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Schematic } from "@/feature/schematic";
import { client, testProjectKey } from "@/feature/schematic/testutil";
import { createActiveState } from "@/platform/project/testutil";
import { renderVisible, select } from "@/platform/selector/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { createConsoleWrapper, resolveFocusedTab } from "@/testutil";

const roles = new RoleClients(client);

const { SECTION } = Schematic.Example;
const EXAMPLES = SECTION.groups?.flatMap((g) => g.selectables) ?? [];

interface Export {
  name: string;
  nodes: unknown[];
  edges: unknown[];
}

// The example files, by the name that each gives its copy.
const FILES = new Map(
  readdirSync(import.meta.dirname)
    .filter((f) => f.endsWith(".json"))
    .map((f): [string, Export] => {
      const file = JSON.parse(readFileSync(join(import.meta.dirname, f), "utf8"));
      return [file.name, file];
    }),
);

/** refOf returns the symbol that a node or its wall draws, if any. */
const refOf = (config: schematic.NodeConfig): schematic.symbol.Ref | undefined => {
  if (config.variant === "symbol") return config.spec;
  if (config.variant === "group_box") return config.wall?.outline;
  return undefined;
};

/** handlesOf returns the keys of the handles that a node offers to a line. */
const handlesOf = (config: schematic.NodeConfig): string[] => {
  if (config.variant === "tank") return Object.keys(config.nozzles);
  if (config.variant === "off_page_reference") return ["1", "2"];
  const ref = refOf(config);
  if (ref?.type !== "builtin") return [];
  return PSchematic.Node.BUILTINS.get(ref.name)?.handles.map((h) => h.key) ?? [];
};

describe("schematic/Example", () => {
  it("should offer the refrigerator, the engine stand, and the vehicle", () => {
    expect(SECTION.title).toBe("Examples");
    expect(EXAMPLES.map((e) => e.title)).toEqual([
      "Dilution refrigerator",
      "Engine stand",
      "Vehicle",
    ]);
  });

  describe.each(EXAMPLES)("$title", (example) => {
    it("should copy into the active project and open in view mode", async () => {
      const proj = await client.projects.retrieve(await testProjectKey());
      const { wrapper, store } = await createConsoleWrapper({
        client,
        preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
      });
      const useCopy = () => ({
        copy: example.useOnSelect(),
        notifications: Status.useNotifications(),
      });
      const { result } = renderHook(useCopy, { wrapper });
      act(() => result.current.copy());
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) => t.variant === "resource",
      );
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      expect(tab.resource.type).toBe(schematic.TYPE_RESOURCE_ID.type);
      const copy = await client.schematics.retrieve(tab.resource.key);
      expect(copy.name).toBe(example.title);
      expect(copy.project).toBe(proj.key);
      expect(copy.nodes.length).toBeGreaterThan(0);
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], copy.key)
            ?.editable,
        ).toBe(false),
      );
      expect(result.current.notifications.statuses).toEqual([]);
    });

    it("should copy once for a second pick made while the first copies", async () => {
      const proj = await client.projects.retrieve(await testProjectKey());
      const { wrapper, store } = await createConsoleWrapper({
        client,
        preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
      });
      const imports = vi.spyOn(client.imex, "import");
      try {
        const { result } = renderHook(() => example.useOnSelect(), { wrapper });
        act(() => {
          result.current();
          result.current();
        });
        await resolveFocusedTab(store, client, (t) => t.variant === "resource");
        expect(imports).toHaveBeenCalledTimes(1);
      } finally {
        imports.mockRestore();
      }
    });

    it("should open the copy in a new tab once another pick replaced the selector", async () => {
      const proj = await client.projects.retrieve(await testProjectKey());
      const { wrapper, store } = await createConsoleWrapper({
        client,
        preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
      });
      const { result, unmount } = renderHook(
        () => example.useOnSelect({ tabKey: "selector" }),
        { wrapper },
      );
      act(() => result.current());
      // A pick that opens at once, such as a line plot, takes the selector's tab.
      unmount();
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) => t.variant === "resource",
      );
      expect(tab.key).not.toBe("selector");
    });

    it("should keep every node and line, each symbol drawn by a built-in", async () => {
      const proj = await client.projects.retrieve(await testProjectKey());
      const { wrapper, store } = await createConsoleWrapper({
        client,
        preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
      });
      select(example, wrapper);
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) => t.variant === "resource",
      );
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      const { nodes, edges } = await client.schematics.retrieve(tab.resource.key);
      const file = FILES.get(example.title);
      if (file == null) throw new Error(`no example file is named ${example.title}`);
      expect(nodes).toHaveLength(file.nodes.length);
      expect(edges).toHaveLength(file.edges.length);
      const missing = nodes.flatMap(({ key, config }) => {
        const ref = refOf(config);
        if (ref == null) return [];
        if (ref.type === "builtin" && PSchematic.Node.BUILTINS.has(ref.name)) return [];
        return [`${key}: ${JSON.stringify(ref)}`];
      });
      expect(missing).toEqual([]);
      const byKey = new Map(nodes.map((n) => [n.key, n]));
      const loose = edges.flatMap(({ key, source, target }) =>
        [source, target].flatMap(({ node, param }) => {
          const found = byKey.get(node);
          if (found != null && handlesOf(found.config).includes(param)) return [];
          return [`${key}: ${node}.${param}`];
        }),
      );
      expect(loose).toEqual([]);
    });
  });
});

describe("schematic/Example permissions", () => {
  const [example] = EXAMPLES;

  it("should be visible to an engineer", async () => {
    const { wrapper } = await createConsoleWrapper({
      client: await roles.get("Engineer"),
    });
    const { result } = renderVisible(example, schematic.TYPE_RESOURCE_ID, wrapper);
    await waitFor(() => expect(result.current.visible).toBe(true));
  });

  it("should not be visible to a viewer", async () => {
    const { wrapper } = await createConsoleWrapper({
      client: await roles.get("Viewer"),
    });
    const { result } = renderVisible(example, schematic.TYPE_RESOURCE_ID, wrapper);
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });

  describe("with an active project", () => {
    /** Renders the example for a user who may create schematics and may take the
     * actions on projects. */
    const renderFor = async (projectActions: TestPolicy["actions"]) => {
      const proj = await client.projects.retrieve(await testProjectKey());
      const restricted = await createTestClientWithPolicy(client, [
        {
          name: uuid.create(),
          objects: [schematic.TYPE_RESOURCE_ID],
          actions: ["retrieve", "create"],
        },
        {
          name: uuid.create(),
          objects: [project.TYPE_RESOURCE_ID],
          actions: projectActions,
        },
        {
          name: uuid.create(),
          objects: [
            user.TYPE_RESOURCE_ID,
            access.role.TYPE_RESOURCE_ID,
            access.policy.TYPE_RESOURCE_ID,
          ],
          actions: ["retrieve"],
        },
      ]);
      const { wrapper } = await createConsoleWrapper({
        client: restricted,
        preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(proj) },
      });
      return renderVisible(example, schematic.TYPE_RESOURCE_ID, wrapper);
    };

    it("should be visible to a user who may update the project", async () => {
      const { result } = await renderFor(["retrieve", "update"]);
      await waitFor(() => expect(result.current.visible).toBe(true));
    });

    it("should not be visible to a user who may not update the project", async () => {
      const { result } = await renderFor(["retrieve"]);
      await waitFor(() => expect(result.current.loaded).toBe(true));
      expect(result.current.visible).toBe(false);
    });
  });
});

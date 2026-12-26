// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type project, query, schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { color, deep, uuid, type xy } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  renderHook,
  waitFor,
  within,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import {
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";
import type { z } from "zod";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { Schematic } from "@/schematic";
import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  renderHookSuspended,
  renderSuspendable,
} from "@/testutil";

const path = deep.path<schematic.TankNodeConfig>();
const element = deep.path<z.infer<typeof schematic.elementConfigZ>>();
const pipePath = deep.path<schematic.PipeEdgeConfig>();

const client = createTestClient();

const createTestSchematic = async (projectKey: string): Promise<schematic.Schematic> =>
  await client.schematics.create({
    project: projectKey,
    name: `test_schematic_${uuid.create()}`,
    nodes: [
      { key: "n1", position: { x: 0, y: 0 }, config: { variant: "tank" } },
      { key: "n2", position: { x: 10, y: 10 }, config: { variant: "tank" } },
    ],
    edges: [
      {
        key: "e1",
        source: { node: "n1", param: "out" },
        target: { node: "n2", param: "in" },
        config: { variant: "pipe" },
      },
    ],
  });

const pipe = (extra: object = {}): schematic.EdgeConfig =>
  schematic.edgeConfigZ.parse({ variant: "pipe", ...extra });

// Loads the schematic at `key` into the cache. Uses a single-hook bootstrap
// component so the suspending `useEnsure` is not followed by
// additional hooks; that shape trips a React 19 concurrent-replay warning.
const loadSchematic = async (
  Wrapper: FC<PropsWithChildren>,
  key: string,
): Promise<ReturnType<typeof render>> => {
  const Bootstrap = (): ReactElement => {
    Schematic.useEnsure({ key });
    return <div data-testid="loaded" />;
  };
  const utils = await renderSuspendable(<Bootstrap />, Wrapper);
  await within(utils.container).findByTestId("loaded");
  return utils;
};

describe("schematic queries", () => {
  let Wrapper: FC<PropsWithChildren>;
  let proj: project.Project;
  beforeAll(async () => {
    [Wrapper, proj] = await Promise.all([
      createAsyncSynnaxWrapper({ client }),
      client.projects.create({ name: `project_${uuid.create()}` }),
    ]);
  });

  describe("use", () => {
    it("suspends until the schematic loads, then returns it", async () => {
      const schem = await createTestSchematic(proj.key);

      const Display = (): ReactElement => {
        const s = Schematic.use({ key: schem.key });
        return <div data-testid="name">{s.name}</div>;
      };

      const utils = await renderSuspendable(<Display />, Wrapper);

      await waitFor(() =>
        expect(utils.queryByTestId("name")?.textContent).toBe(schem.name),
      );
    });

    it("resolves synchronously without suspending when already in the store", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);

      const Display = (): ReactElement => {
        const s = Schematic.use({ key: schem.key });
        return <div data-testid="name">{s.name}</div>;
      };

      const utils = await renderSuspendable(
        <Display />,
        Wrapper,
        <div data-testid="fallback" />,
      );

      expect(utils.queryByTestId("fallback")).toBeNull();
      expect(utils.queryByTestId("name")?.textContent).toBe(schem.name);
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the schematics with the keys", async () => {
      const [a, b] = await Promise.all([
        createTestSchematic(proj.key),
        createTestSchematic(proj.key),
      ]);
      await expectMultiple(Schematic.useMultiple, [a.key, b.key], Wrapper);
    });

    it("should update when one of the schematics changes", async () => {
      const [a, b] = await Promise.all([
        createTestSchematic(proj.key),
        createTestSchematic(proj.key),
      ]);
      await expectMultipleRename(
        Schematic.useMultiple,
        [a.key, b.key],
        async (key, name) => await client.schematics.rename(key, name),
        Wrapper,
      );
    });
  });

  describe("useEnsure", () => {
    it("populates the store so downstream selectors resolve", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(() => Schematic.useAllNodes({ key: schem.key }), {
        wrapper: Wrapper,
      });
      expect(result.current.map((n) => n.key)).toEqual(["n1", "n2"]);
    });
  });

  describe("useTombstone", () => {
    it("reports the corpse on delete and clears it when the schematic is restored", async () => {
      const doomed = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, doomed.key);

      const { result } = renderHook(() => Schematic.useTombstone({ key: doomed.key }), {
        wrapper: Wrapper,
      });
      expect(result.current).toBeNull();

      await client.schematics.delete(doomed.key);
      await waitFor(() => expect(result.current?.name).toBe(doomed.name));

      // Restoring re-creates from the corpse, which keeps the original key.
      // The read heals off the cache alone: no boundary reset, no refetch.
      const corpse = query.requireCorpse(
        client.schematics.watch(doomed.key).getCached(),
      );
      await client.schematics.create({ ...corpse, project: proj.key });
      await waitFor(() => expect(result.current).toBeNull());
    });
  });

  describe("selectors", () => {
    let schem: schematic.Schematic;
    beforeAll(async () => {
      schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
    });

    it("throws a DeletedError naming the corpse once the schematic is deleted", async () => {
      const doomed = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, doomed.key);
      await client.schematics.delete(doomed.key);
      await waitFor(() =>
        expect(
          query.Deleted.matches(client.schematics.watch(doomed.key).getCached()),
        ).toBe(true),
      );

      const caught: Error[] = [];
      const Fallback = ({ error }: Errors.FallbackProps): null => {
        caught.push(error);
        return null;
      };
      const BoundaryWrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Wrapper>
          <Errors.SuspenseBoundary loading={null} FallbackComponent={Fallback}>
            {children}
          </Errors.SuspenseBoundary>
        </Wrapper>
      );
      BoundaryWrapper.displayName = "BoundaryWrapper";

      renderHook(() => Schematic.useName({ key: doomed.key }), {
        wrapper: BoundaryWrapper,
        onCaughtError: () => {},
      });
      await waitFor(() => expect(caught.length).toBeGreaterThan(0));
      const error = caught[0];
      assert(Flux.DeletedError.matches(error));
      expect(error.corpseName).toBe(doomed.name);
      const corpse = query.requireCorpse(
        client.schematics.watch(doomed.key).getCached(),
      );
      expect(corpse.key).toBe(doomed.key);
    });

    it("useAllEdges returns the schematic's edges", () => {
      const { result } = renderHook(() => Schematic.useAllEdges({ key: schem.key }), {
        wrapper: Wrapper,
      });
      expect(result.current.map((e) => e.key)).toEqual(["e1"]);
    });

    it("useElementConfig returns a config by element key", () => {
      const { result } = renderHook(
        () =>
          Schematic.useElementConfig({
            key: schem.key,
            elKey: "n1",
          }),
        { wrapper: Wrapper },
      );
      expect((result.current as { variant: string }).variant).toBe("tank");
    });

    it("useNodes returns nodes for the requested keys", () => {
      const { result } = renderHook(
        () => Schematic.useNodes({ key: schem.key, keys: ["n1", "n2"] }),
        { wrapper: Wrapper },
      );
      expect(result.current.map((n) => n.key)).toEqual(["n1", "n2"]);
    });

    it("useNodes omits missing keys without throwing", () => {
      const { result } = renderHook(
        () =>
          Schematic.useNodes({
            key: schem.key,
            keys: ["n1", "missing", "n2"],
          }),
        { wrapper: Wrapper },
      );
      expect(result.current.map((n) => n.key)).toEqual(["n1", "n2"]);
    });

    it("useNodes returns an empty array when keys is empty", () => {
      const { result } = renderHook(
        () => Schematic.useNodes({ key: schem.key, keys: [] }),
        { wrapper: Wrapper },
      );
      expect(result.current).toEqual([]);
    });

    it("useConfigs returns a map keyed by element key", () => {
      const { result } = renderHook(
        () => Schematic.useConfigs({ key: schem.key, keys: ["n1", "n2"] }),
        { wrapper: Wrapper },
      );
      expect(Array.from(result.current.keys())).toEqual(["n1", "n2"]);
      expect((result.current.get("n1") as { variant: string }).variant).toBe("tank");
      expect((result.current.get("n2") as { variant: string }).variant).toBe("tank");
    });

    it("useConfigs omits missing keys instead of shifting positions", () => {
      const { result } = renderHook(
        () =>
          Schematic.useConfigs({
            key: schem.key,
            keys: ["n1", "missing", "n2"],
          }),
        { wrapper: Wrapper },
      );
      expect(Array.from(result.current.keys())).toEqual(["n1", "n2"]);
      expect(result.current.has("missing")).toBe(false);
      expect((result.current.get("n2") as { variant: string }).variant).toBe("tank");
    });

    it("useConfigs returns an empty map when keys is empty", () => {
      const { result } = renderHook(
        () => Schematic.useConfigs({ key: schem.key, keys: [] }),
        { wrapper: Wrapper },
      );
      expect(result.current.size).toBe(0);
    });

    it("useParentOf maps grouped nodes to their group", async () => {
      const isolated = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, isolated.key);
      const { result } = renderHook(
        () => ({
          parentOf: Schematic.useParentOf({ key: isolated.key }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      expect(result.current.parentOf.size).toBe(0);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: isolated.key,
          actions: [
            schematic.setNode({
              node: {
                key: "g1",
                position: { x: 0, y: 0 },
                config: { variant: "group_box" },
              },
            }),
            schematic.set({ path: ["nodes", "n1", "parent"], value: "g1" }),
            schematic.set({ path: ["nodes", "n2", "parent"], value: "g1" }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.parentOf.get("n1")).toBe("g1");
        expect(result.current.parentOf.get("n2")).toBe("g1");
      });
    });

    it("useNodes keeps its reference when an unrelated node changes", async () => {
      const isolated = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, isolated.key);
      const { result } = renderHook(
        () => ({
          nodes: Schematic.useNodes({ key: isolated.key, keys: ["n1"] }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      const initial = result.current.nodes;
      expect(initial.map((n) => n.key)).toEqual(["n1"]);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: isolated.key,
          actions: [
            schematic.setNodePosition({ key: "n2", position: { x: 50, y: 50 } }),
          ],
        });
      });
      expect(result.current.nodes).toBe(initial);
    });

    it("useNodes returns a new array when a requested node changes", async () => {
      const isolated = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, isolated.key);
      const { result } = renderHook(
        () => ({
          nodes: Schematic.useNodes({ key: isolated.key, keys: ["n1"] }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      const initial = result.current.nodes;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: isolated.key,
          actions: [
            schematic.setNodePosition({ key: "n1", position: { x: 99, y: 99 } }),
          ],
        });
      });
      await waitFor(() => {
        expect(result.current.nodes).not.toBe(initial);
        expect(result.current.nodes[0].position).toEqual({ x: 99, y: 99 });
      });
    });

    it("useConfigs keeps its reference when an unrelated change occurs", async () => {
      const isolated = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, isolated.key);
      const { result } = renderHook(
        () => ({
          configs: Schematic.useConfigs({
            key: isolated.key,
            keys: ["n1", "n2"],
          }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      const initial = result.current.configs;
      expect(initial.size).toBe(2);
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: isolated.key,
          actions: [schematic.setNodePosition({ key: "n1", position: { x: 5, y: 5 } })],
        });
      });
      expect(result.current.configs).toBe(initial);
    });
  });

  describe("useElementName", () => {
    it("should return the name of a node or a line and follow a rename", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          node: Schematic.useElementName({ key: schem.key, elKey: "n1" }),
          line: Schematic.useElementName({ key: schem.key, elKey: "e1" }),
          gone: Schematic.useElementName({ key: schem.key, elKey: "nope" }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      expect(result.current.gone).toBe("");
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: schem.key,
          actions: [
            Schematic.renameElement("nodes", "n1", "TK-1"),
            Schematic.renameElement("edges", "e1", "FUEL-1"),
          ],
        });
      });
      await waitFor(() => {
        const { node, line } = result.current;
        expect({ node, line }).toEqual({ node: "TK-1", line: "FUEL-1" });
      });
    });

    it("should render only the element that a rename changes", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
      const Name = ({ elKey }: { elKey: string }): ReactElement => (
        <span>{Schematic.useElementName({ key: schem.key, elKey })}</span>
      );
      const { Counted, counts } = createRenderCounter();
      const names = render(
        <>
          {["n1", "n2", "e1"].map((k) => (
            <Counted key={k} id={k}>
              <Name elKey={k} />
            </Counted>
          ))}
        </>,
        { wrapper: Wrapper },
      );
      const { result } = renderHook(() => Schematic.useDispatch(), {
        wrapper: Wrapper,
      });
      await act(async () => {
        await result.current.dispatchAsync({
          key: schem.key,
          actions: [Schematic.renameElement("nodes", "n1", "TK-1")],
        });
      });
      await within(names.container).findByText("TK-1");
      expect([...counts.keys()]).toEqual(["n1"]);
    });
  });

  describe("useCreate", () => {
    it("creates a schematic and caches it", async () => {
      const { result } = renderHook(() => Schematic.useCreate(), {
        wrapper: Wrapper,
      });

      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          name: "created_schematic",
          project: proj.key,
        });
      });

      await waitFor(() => {
        expect(result.current.variant).toBe("success");
      });
      expect(result.current.data?.name).toBe("created_schematic");
      expect(result.current.data?.project).toBe(proj.key);

      await loadSchematic(Wrapper, key);
      const { result: selected } = renderHook(() => Schematic.useName({ key }), {
        wrapper: Wrapper,
      });
      expect(selected.current).toBe("created_schematic");

      const retrieved = await client.schematics.retrieve(key);
      expect(retrieved.name).toBe("created_schematic");
    });

    it("numbers a taken name and caches the stored one", async () => {
      const name = `taken_${uuid.create()}`;
      await client.schematics.create({ name, project: proj.key });
      const { result } = renderHook(() => Schematic.useCreate(), { wrapper: Wrapper });
      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({ key, name, project: proj.key });
      });
      expect(result.current.data?.name).toBe(`${name} (1)`);
      const cached = client.schematics.watch(key).getCached();
      assert(query.isLive(cached));
      expect(cached.name).toBe(`${name} (1)`);
    });
  });

  describe("useRename", () => {
    it("renames a schematic on the server", async () => {
      const schem = await createTestSchematic(proj.key);

      const { result } = renderHook(() => Schematic.useRename(), {
        wrapper: Wrapper,
      });

      await act(async () => {
        await result.current.updateAsync({
          key: schem.key,
          name: "renamed_schematic",
        });
      });

      await waitFor(() => {
        expect(result.current.variant).toBe("success");
      });

      const retrieved = await client.schematics.retrieve(schem.key);
      expect(retrieved.name).toBe("renamed_schematic");
    });

    it("holds the new name in the cache once the rename resolves", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = renderHook(() => Schematic.useRename(), { wrapper: Wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: schem.key, name: "renamed_in_cache" });
      });
      expect(client.schematics.watch(schem.key).getCached()).toMatchObject({
        name: "renamed_in_cache",
      });
    });
  });

  describe("useDelete", () => {
    it("deletes a schematic from the server", async () => {
      const schem = await createTestSchematic(proj.key);

      const { result } = renderHook(() => Schematic.useDelete(), {
        wrapper: Wrapper,
      });

      await act(async () => {
        await result.current.updateAsync(schem.key);
      });

      expect(result.current.variant).toBe("success");
      await expect(client.schematics.retrieve(schem.key)).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("useDispatch", () => {
    it("applies actions to the schematic and updates the store", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);

      const { result: nodes } = renderHook(
        () => Schematic.useAllNodes({ key: schem.key }),
        { wrapper: Wrapper },
      );
      expect(nodes.current.find((n) => n.key === "n1")?.position).toEqual({
        x: 0,
        y: 0,
      });

      const { result: dispatchHook } = renderHook(() => Schematic.useDispatch(), {
        wrapper: Wrapper,
      });

      await act(async () => {
        await dispatchHook.current.dispatchAsync({
          key: schem.key,
          actions: [
            schematic.setNodePosition({
              key: "n1",
              position: { x: 100, y: 200 },
            }),
          ],
        });
      });

      await waitFor(() =>
        expect(nodes.current.find((n) => n.key === "n1")?.position).toEqual({
          x: 100,
          y: 200,
        }),
      );
    });

    it("should keep a member that the batch holds in place when its group moves", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          nodes: Schematic.useAllNodes({ key: schem.key }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      const dispatch = async (...actions: schematic.Action[]): Promise<void> =>
        await act(async () => {
          await result.current.dispatch.dispatchAsync({ key: schem.key, actions });
        });
      const at = (key: string) => result.current.nodes.find((n) => n.key === key);
      await dispatch(
        schematic.setNode({
          node: {
            key: "g",
            position: { x: -20, y: -40 },
            zIndex: -1,
            config: { variant: "group_box" },
          },
        }),
        schematic.set({ path: ["nodes", "n1", "parent"], value: "g" }),
        schematic.set({ path: ["nodes", "n2", "parent"], value: "g" }),
      );
      await waitFor(() => expect(at("n2")?.parent).toEqual("g"));
      await dispatch(
        schematic.setNodePosition({ key: "g", position: { x: 80, y: -40 } }),
        schematic.setNodePosition({ key: "n1", position: { x: 0, y: 0 } }),
      );
      await waitFor(() => expect(at("n2")?.position).toEqual({ x: 110, y: 10 }));
      expect(at("n1")?.position).toEqual({ x: 0, y: 0 });
    });

    it("should refit a group box when heal removes a junction in it", async () => {
      const tank = (
        key: string,
        x: number,
        y: number,
        parent?: string,
      ): z.input<typeof schematic.nodeZ> => ({
        key,
        position: { x, y },
        ...(parent == null ? {} : { parent }),
        config: { variant: "tank" },
      });
      const line = (
        key: string,
        source: string,
        target: string,
      ): z.input<typeof schematic.edgeZ> => ({
        key,
        source: { node: source, param: "1" },
        target: { node: target, param: "1" },
        config: pipe(),
      });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `test_schematic_${uuid.create()}`,
        nodes: [
          { key: "g", position: { x: -20, y: -40 }, config: { variant: "group_box" } },
          {
            key: "j",
            position: { x: 0, y: 0 },
            parent: "g",
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "cross_junction" },
            },
          },
          tank("a", -200, 0),
          tank("b", 100, 100, "g"),
          tank("c", 0, -200),
        ],
        edges: [line("p", "a", "j"), line("q", "j", "b"), line("r", "c", "j")],
      });
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          nodes: Schematic.useAllNodes({ key: schem.key }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: schem.key,
          actions: [schematic.removeEdge({ key: "r" })],
        });
      });
      const at = (key: string) => result.current.nodes.find((n) => n.key === key);
      await waitFor(() => expect(at("j")).toBeUndefined());
      expect(at("g")?.position).toEqual({ x: 80, y: 60 });
    });

    it("should land a new symbol over the symbols of its kind and write only it", async () => {
      const schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          nodes: Schematic.useAllNodes({ key: schem.key }),
          dispatch: Schematic.useDispatch(),
        }),
        { wrapper: Wrapper },
      );
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: schem.key,
          actions: [
            schematic.setNode({
              node: {
                key: "n3",
                position: { x: 20, y: 20 },
                zIndex: -40,
                config: { variant: "tank" },
              },
            }),
          ],
        });
      });
      const z = (key: string) =>
        result.current.nodes.find((n) => n.key === key)?.zIndex;
      await waitFor(() => expect(z("n3")).toBeGreaterThan(0));
      expect([z("n1"), z("n2")]).toEqual([0, 0]);
    });
  });

  describe("useDispatch — edge stroke preprocess", () => {
    const edge = (config: schematic.EdgeConfig): schematic.Edge => ({
      key: "e2",
      source: { node: "n1", param: "out" },
      target: { node: "n2", param: "in" },
      zIndex: 0,
      name: "",
      config,
    });
    const greenTank = schematic.setNode({
      node: {
        key: "n1",
        position: { x: 0, y: 0 },
        config: { variant: "tank", strokeColor: { type: "fixed", value: "#00ff00" } },
      },
    });

    let schem: schematic.Schematic;
    let getEdgeCfg: () => schematic.ElementConfig | undefined;
    let dispatch: (...actions: schematic.Action[]) => Promise<void>;
    let cleanup: () => void;

    beforeEach(async () => {
      schem = await createTestSchematic(proj.key);
      const loadUtils = await loadSchematic(Wrapper, schem.key);
      const cfg = renderHook(
        () => Schematic.useElementConfig({ key: schem.key, elKey: "e2" }),
        { wrapper: Wrapper },
      );
      const disp = renderHook(() => Schematic.useDispatch(), { wrapper: Wrapper });
      getEdgeCfg = () => cfg.result.current;
      dispatch = async (...actions) =>
        await act(async () => {
          await disp.result.current.dispatchAsync({ key: schem.key, actions });
        });
      cleanup = () => {
        cfg.unmount();
        disp.unmount();
        loadUtils.unmount();
      };
    });

    afterEach(() => cleanup());

    it("fills a new edge's stroke from its source symbol", async () => {
      await dispatch(greenTank);
      await dispatch(schematic.addEdge({ edge: edge(pipe()) }));
      await waitFor(() =>
        expect(getEdgeCfg()).toMatchObject({
          variant: "pipe",
          strokeColor: { type: "fixed", value: [0, 255, 0, 255] },
        }),
      );
    });

    it("keeps the stroke a new edge's config chose", async () => {
      await dispatch(greenTank);
      await dispatch(
        schematic.addEdge({
          edge: edge(pipe({ strokeColor: { type: "fixed", value: "#0000ff" } })),
        }),
      );
      await waitFor(() =>
        expect(getEdgeCfg()).toMatchObject({
          variant: "pipe",
          strokeColor: { type: "fixed", value: [0, 0, 255, 255] },
        }),
      );
    });

    it("leaves a new edge alone when its source symbol has no stroke", async () => {
      await dispatch(schematic.addEdge({ edge: edge(pipe()) }));
      await waitFor(() => expect(getEdgeCfg()).toMatchObject({ variant: "pipe" }));
      expect(getEdgeCfg()).not.toHaveProperty("strokeColor");
    });

    it("keeps an edge without a stroke when the batch adds it again", async () => {
      await dispatch(schematic.addEdge({ edge: edge(pipe()) }));
      await dispatch(greenTank);
      const moved = { ...edge(pipe()), target: { node: "n2", param: "out" } };
      await dispatch(
        schematic.removeEdge({ key: moved.key }),
        schematic.addEdge({ edge: moved }),
      );
      await waitFor(async () => {
        const stored = await client.schematics.retrieve(schem.key);
        expect(stored.edges.find((e) => e.key === moved.key)?.target.param).toBe("out");
      });
      expect(getEdgeCfg()).not.toHaveProperty("strokeColor");
    });
  });

  describe("useDispatch — edge segment preprocess", () => {
    const SEGMENTS: Schematic.Edge.Segmented.connector.Segment[] = [
      { direction: "x", length: 50 },
      { direction: "y", length: 30 },
      { direction: "x", length: 50 },
    ];

    interface EdgeCfg {
      variant?: string;
      strokeColor?: schematic.PipeEdgeConfig["strokeColor"];
      segments?: Schematic.Edge.Segmented.connector.Segment[];
      bends?: xy.XY[];
    }
    const asEdgeCfg = (raw: unknown): EdgeCfg | undefined => raw as EdgeCfg | undefined;
    const setSegments = (segments: Schematic.Edge.Segmented.connector.Segment[]) =>
      schematic.set({ path: ["edges", "e1", "config", "segments"], value: segments });

    let schem: schematic.Schematic;
    let getEdgeCfg: () => EdgeCfg | undefined;
    let getNode: (k: string) => schematic.Node | undefined;
    let dispatch: (...actions: schematic.Action[]) => Promise<void>;
    let dispatchFrames: (...frames: schematic.Action[]) => Promise<void>;
    let undo: () => Promise<void>;
    let cleanup: () => void;

    beforeEach(async () => {
      schem = await createTestSchematic(proj.key);
      const loadUtils = await loadSchematic(Wrapper, schem.key);

      const edge = renderHook(
        () => Schematic.useElementConfig({ key: schem.key, elKey: "e1" }),
        { wrapper: Wrapper },
      );
      const all = renderHook(() => Schematic.useAllNodes({ key: schem.key }), {
        wrapper: Wrapper,
      });
      const disp = renderHook(() => Schematic.useDispatch(), {
        wrapper: Wrapper,
      });
      const und = renderHook(() => Schematic.useUndo({ key: schem.key }), {
        wrapper: Wrapper,
      });

      getEdgeCfg = () => asEdgeCfg(edge.result.current);
      getNode = (k) => all.result.current.find((n) => n.key === k);
      dispatch = async (...actions) =>
        await act(async () => {
          await disp.result.current.dispatchAsync({ key: schem.key, actions });
        });
      // Sends each frame as its own dispatch with no wait for the one before, as the
      // frames of a drag go out, so every frame lands in one coalesce window.
      dispatchFrames = async (...frames) =>
        await act(async () => {
          await Promise.all(
            frames.map((frame) =>
              disp.result.current.dispatchAsync({ key: schem.key, actions: [frame] }),
            ),
          );
        });
      undo = async () =>
        await act(async () => {
          und.result.current.undo();
        });
      cleanup = () => {
        edge.unmount();
        all.unmount();
        disp.unmount();
        und.unmount();
        loadUtils.unmount();
      };
    });

    afterEach(() => cleanup());

    it("adjusts a connected edge's stored segments when its source node moves", async () => {
      await dispatch(setSegments(SEGMENTS));
      await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(SEGMENTS));

      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
      );
      await waitFor(() =>
        expect(getEdgeCfg()?.segments).toEqual([
          { direction: "x", length: 30 },
          { direction: "y", length: 30 },
          { direction: "x", length: 50 },
        ]),
      );
    });

    it("writes only the segments of a connected edge", async () => {
      await dispatch(setSegments(SEGMENTS));
      await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(SEGMENTS));
      const send = spyOnSend(client);
      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
      );
      const [req] = dispatchesTo(send, "/schematic/dispatch", schem.key);
      expect(req).toMatchObject({
        actions: [
          { type: "set_node_position" },
          { type: "set", set: { path: ["edges", "e1", "config", "segments"] } },
        ],
      });
    });

    it("writes no segments when the edge has no stored segments", async () => {
      expect(getEdgeCfg()?.segments).toEqual([]);
      const send = spyOnSend(client);
      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
      );
      await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 20, y: 0 }));
      const [req] = dispatchesTo(send, "/schematic/dispatch", schem.key);
      expect(req).toMatchObject({ actions: [{ type: "set_node_position" }] });
      expect(getEdgeCfg()?.segments).toEqual([]);
    });

    it("leaves edge segments alone when source and target move by equal deltas", async () => {
      await dispatch(setSegments(SEGMENTS));
      await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(SEGMENTS));

      // n1 at (0,0), n2 at (10,10). Shift both by (+20, +5).
      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 5 } }),
        schematic.setNodePosition({ key: "n2", position: { x: 30, y: 15 } }),
      );
      await waitFor(() => {
        expect(getNode("n1")?.position).toEqual({ x: 20, y: 5 });
        expect(getNode("n2")?.position).toEqual({ x: 30, y: 15 });
      });
      expect(getEdgeCfg()?.segments).toEqual(SEGMENTS);
    });

    describe("a batch that reshapes a line and moves its symbols", () => {
      const BENDS = [
        { x: 4, y: 0 },
        { x: 4, y: 10 },
      ];
      const setBends = (value: xy.XY[]) =>
        schematic.set({ path: ["edges", "e1", "config", "bends"], value });
      const moveBoth = () => [
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 5 } }),
        schematic.setNodePosition({ key: "n2", position: { x: 30, y: 15 } }),
      ];

      it("should carry the corners of a line that the batch does not reshape", async () => {
        await dispatch(setBends(BENDS));
        await dispatch(...moveBoth());
        await waitFor(() =>
          expect(getEdgeCfg()?.bends).toEqual([
            { x: 24, y: 5 },
            { x: 24, y: 15 },
          ]),
        );
      });

      it("should keep the corners that the batch sets", async () => {
        await dispatch(setBends(BENDS));
        const bends = [{ x: 25, y: 5 }];
        await dispatch(...moveBoth(), setBends(bends));
        await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 20, y: 5 }));
        expect(getEdgeCfg()?.bends).toEqual(bends);
      });

      it("should keep the segments that the batch clears when one symbol moves", async () => {
        await dispatch(setSegments(SEGMENTS));
        await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(SEGMENTS));
        await dispatch(
          schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
          setSegments([]),
        );
        await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 20, y: 0 }));
        expect(getEdgeCfg()?.segments).toEqual([]);
      });
    });

    it("preserves non-segment edge config fields when a connected node moves", async () => {
      await dispatch(
        schematic.set({
          path: ["edges", "e1", "config"],
          value: pipe({
            strokeColor: { type: "fixed", value: "#ff00ff" },
            segments: SEGMENTS,
          }),
        }),
      );
      await waitFor(() =>
        expect(getEdgeCfg()).toMatchObject({
          variant: "pipe",
          strokeColor: { type: "fixed", value: [255, 0, 255, 255] },
          segments: SEGMENTS,
        }),
      );

      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
      );
      await waitFor(() => {
        const cfg = getEdgeCfg();
        expect(cfg?.variant).toBe("pipe");
        expect(cfg?.strokeColor).toEqual({ type: "fixed", value: [255, 0, 255, 255] });
        expect(cfg?.segments?.[0]).toEqual({ direction: "x", length: 30 });
      });
    });

    it("propagates dispatched actions to a second client via sy_schematic_set", async () => {
      const clientB = createTestClient();
      const WrapperB = await createAsyncSynnaxWrapper({ client: clientB });
      await loadSchematic(WrapperB, schem.key);

      const { result: nodesB } = renderHook(
        () => Schematic.useAllNodes({ key: schem.key }),
        { wrapper: WrapperB },
      );

      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 50, y: 50 } }),
      );

      await waitFor(() => {
        expect(getNode("n1")?.position).toEqual({ x: 50, y: 50 });
        expect(nodesB.current.find((n) => n.key === "n1")?.position).toEqual({
          x: 50,
          y: 50,
        });
      });
    });

    it("dedups its own echo so undo fully reverts a dispatched action", async () => {
      const clientB = createTestClient();
      const WrapperB = await createAsyncSynnaxWrapper({ client: clientB });
      await loadSchematic(WrapperB, schem.key);

      const { result: nodesB } = renderHook(
        () => Schematic.useAllNodes({ key: schem.key }),
        { wrapper: WrapperB },
      );

      await dispatch(
        schematic.setNodePosition({ key: "n1", position: { x: 50, y: 50 } }),
      );
      await waitFor(() =>
        expect(nodesB.current.find((n) => n.key === "n1")?.position).toEqual({
          x: 50,
          y: 50,
        }),
      );

      await undo();
      await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 0, y: 0 }));
    });

    it("coalesces successive moves into a single undo step", async () => {
      const longSegments: Schematic.Edge.Segmented.connector.Segment[] = [
        { direction: "x", length: 200 },
        { direction: "y", length: 30 },
        { direction: "x", length: 50 },
      ];

      await dispatch(setSegments(longSegments));
      await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(longSegments));

      await dispatchFrames(
        schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } }),
        schematic.setNodePosition({ key: "n1", position: { x: 40, y: 0 } }),
      );
      await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 40, y: 0 }));

      await undo();

      await waitFor(() => {
        expect(getNode("n1")?.position).toEqual({ x: 0, y: 0 });
        expect(getEdgeCfg()?.segments).toEqual(longSegments);
      });
    });

    it("undoes a whole drag in one step when its last frame moves nothing", async () => {
      await dispatch(setSegments(SEGMENTS));
      await waitFor(() => expect(getEdgeCfg()?.segments).toEqual(SEGMENTS));
      const to = schematic.setNodePosition({ key: "n1", position: { x: 20, y: 0 } });
      await dispatch(to);
      await dispatch(to);
      await waitFor(() => expect(getNode("n1")?.position).toEqual({ x: 20, y: 0 }));

      await undo();

      await waitFor(() => {
        expect(getNode("n1")?.position).toEqual({ x: 0, y: 0 });
        expect(getEdgeCfg()?.segments).toEqual(SEGMENTS);
      });
    });
  });

  describe("useGroup / useUngroup", () => {
    const call = async (fn: () => string[] | null): Promise<string[] | null> => {
      let out: string[] | null = null;
      await act(async () => {
        out = fn();
      });
      return out;
    };

    let schem: schematic.Schematic;
    let ScopedWrapper: FC<PropsWithChildren>;

    beforeEach(async () => {
      schem = await createTestSchematic(proj.key);
      await loadSchematic(Wrapper, schem.key);
      const Scoped: FC<PropsWithChildren> = ({ children }) => (
        <Wrapper>
          <Schematic.Scope.Provider value={schem.key}>
            {children}
          </Schematic.Scope.Provider>
        </Wrapper>
      );
      Scoped.displayName = "ScopedWrapper";
      ScopedWrapper = Scoped;
    });

    it("should insert a group and return the keys to select, group first", async () => {
      const { result } = renderHook(
        () => ({
          group: Schematic.useGroup(),
          nodes: Schematic.useAllNodes(),
          configs: Schematic.useAllConfigs(),
        }),
        { wrapper: ScopedWrapper },
      );
      const selection = await call(() => result.current.group(["n1", "n2"]));
      assert(selection != null);
      expect(selection.slice(1)).toEqual(["n1", "n2"]);
      const groupKey = selection[0];
      await waitFor(() => {
        expect(result.current.configs[groupKey]?.variant).toEqual("group_box");
        const parents = result.current.nodes
          .filter((n) => n.key === "n1" || n.key === "n2")
          .map((n) => n.parent);
        expect(parents).toEqual([groupKey, groupKey]);
        const groupNode = result.current.nodes.find((n) => n.key === groupKey);
        expect(groupNode?.zIndex).toEqual(-1);
        expect(groupNode?.position).toEqual({ x: -20, y: -40 });
      });
    });

    it("should group as one undoable step", async () => {
      const { result } = renderHook(
        () => ({
          group: Schematic.useGroup(),
          configs: Schematic.useAllConfigs(),
          undo: Schematic.useUndo(),
        }),
        { wrapper: ScopedWrapper },
      );
      const selection = await call(() => result.current.group(["n1", "n2"]));
      assert(selection != null);
      const groupKey = selection[0];
      await waitFor(() => expect(result.current.configs[groupKey]).toBeDefined());
      await act(async () => {
        result.current.undo.undo();
      });
      await waitFor(() => expect(result.current.configs[groupKey]).toBeUndefined());
    });

    it("should remove the group on ungroup and return the freed members", async () => {
      const { result } = renderHook(
        () => ({
          group: Schematic.useGroup(),
          ungroup: Schematic.useUngroup(),
          nodes: Schematic.useAllNodes(),
          configs: Schematic.useAllConfigs(),
        }),
        { wrapper: ScopedWrapper },
      );
      const selection = await call(() => result.current.group(["n1", "n2"]));
      assert(selection != null);
      const groupKey = selection[0];
      await waitFor(() => expect(result.current.configs[groupKey]).toBeDefined());
      const freed = await call(() => result.current.ungroup([groupKey]));
      expect(freed).toEqual(["n1", "n2"]);
      await waitFor(() => {
        expect(result.current.configs[groupKey]).toBeUndefined();
        expect(result.current.nodes.some((n) => n.key === groupKey)).toEqual(false);
        expect(result.current.nodes.every((n) => n.parent == null)).toEqual(true);
      });
    });

    it("should return null when the selection cannot be grouped", async () => {
      const { result } = renderHook(() => Schematic.useGroup(), {
        wrapper: ScopedWrapper,
      });
      const selection = await call(() => result.current(["n1"]));
      expect(selection).toBeNull();
    });

    it("should return null when ungrouping a selection with no group", async () => {
      const { result } = renderHook(() => Schematic.useUngroup(), {
        wrapper: ScopedWrapper,
      });
      const freed = await call(() => result.current(["n1"]));
      expect(freed).toBeNull();
    });
  });

  describe("useConfigForm", () => {
    const remote = createTestClient();

    beforeEach(async () => await waitForStreamLive(client.connection));

    afterEach(() => {
      vi.restoreAllMocks();
    });

    const renderForm = async (key: schematic.Key, elKey = "n1") =>
      await renderHookSuspended(
        ({ elKey }: { elKey: string }) => Schematic.useConfigForm({ key, elKey }),
        { wrapper: Wrapper, initialProps: { elKey } },
      );

    // A fresh client reads the Core. A streaming client's cache can lag a dispatch.
    const fetchStoredConfig = async (
      key: schematic.Key,
      elKey: string,
    ): Promise<schematic.ElementConfig> => {
      const fresh = createTestClient();
      return fresh.schematics.configsOf(await fresh.schematics.retrieve({ key }))[
        elKey
      ];
    };

    it("should show the element's config", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key);
      expect(result.current.form.value()).toMatchObject({
        variant: "tank",
        scaleVisible: false,
      });
    });

    // Most symbol forms edit at the root of the config.
    it("should add and remove fields with a write of the whole config", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key);
      const tank = result.current.form.value();
      if (tank.variant !== "tank") throw new Error("expected a tank");
      const strokeColor = color.construct("#ff0000");
      const add = {
        ...tank,
        strokeColor: { type: "fixed" as const, value: strokeColor },
      };
      act(() => result.current.form.set(element, add));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "n1")).toHaveProperty("strokeColor");
      const remove = { ...result.current.form.value(), strokeColor: undefined };
      act(() => result.current.form.set(element, remove));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "n1")).not.toHaveProperty(
        "strokeColor",
      );
    });

    it("should replace the config when a whole write changes its variant", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key);
      const next = schematic.elementConfigZ.parse({ variant: "readout" });
      act(() => result.current.form.set(element, next));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "n1")).toMatchObject({
        variant: "readout",
      });
    });

    it("should show the last of two variant changes to an edge", async () => {
      const schem = await client.schematics.create({
        project: proj.key,
        name: "edge_variants",
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: { variant: "tank" } },
          { key: "n2", position: { x: 10, y: 10 }, config: { variant: "tank" } },
        ],
        edges: [
          {
            key: "e1",
            source: { node: "n1", param: "out" },
            target: { node: "n2", param: "in" },
            config: { variant: "pipe", segments: [] },
          },
        ],
      });
      const { result } = await renderHookSuspended(
        () => Schematic.useConfigForm({ key: schem.key, elKey: "e1" }),
        { wrapper: Wrapper },
      );
      act(() => result.current.form.set(element.variant, "electric"));
      act(() => result.current.form.set(element.variant, "hydraulic"));
      expect(result.current.form.get(element.variant).value).toBe("hydraulic");
    });

    it("should send a change of an edge's variant to the Core", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key, "e1");
      act(() => result.current.form.set(element.variant, "electric"));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "e1")).toMatchObject({
        variant: "electric",
      });
    });

    it("should send an edit as a path action into the element's config", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key);
      const send = spyOnSend(client);
      act(() => result.current.form.set(path.scaleVisible, true));
      await act(async () => expect(await result.current.flush()).toBe(true));
      const [req] = dispatchesTo(send, "/schematic/dispatch", schem.key);
      expect(req).toMatchObject({
        actions: [
          {
            type: "set",
            set: {
              path: ["nodes", "n1", "config", "scale_visible"],
              value: true,
            },
          },
        ],
      });
      expect(await fetchStoredConfig(schem.key, "n1")).toMatchObject({
        scaleVisible: true,
      });
    });

    it("should send an edge edit as a path action into the edge's config", async () => {
      const red: schematic.PipeEdgeConfig["strokeColor"] = {
        type: "fixed",
        value: [255, 0, 0, 1],
      };
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key, "e1");
      const send = spyOnSend(client);
      act(() => result.current.form.set(pipePath.strokeColor, red));
      await act(async () => expect(await result.current.flush()).toBe(true));
      const [req] = dispatchesTo(send, "/schematic/dispatch", schem.key);
      expect(req).toMatchObject({
        actions: [
          {
            type: "set",
            set: { path: ["edges", "e1", "config", "stroke_color"] },
          },
        ],
      });
      expect(await fetchStoredConfig(schem.key, "e1")).toMatchObject({
        strokeColor: red,
      });
    });

    it("should show a remote edit to the element", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key);
      await remote.schematics.retrieve({ key: schem.key });
      await act(async () => {
        await remote.schematics.dispatch(
          schem.key,
          schematic.set({
            path: ["nodes", "n1", "config", "scaleVisible"],
            value: true,
          }),
        );
      });
      await waitFor(() =>
        expect(result.current.form.get(path.scaleVisible).value).toBe(true),
      );
    });

    it("should set the first entry of an empty list without keys", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result } = await renderForm(schem.key, "e1");
      const bend = { x: 5, y: 10 };
      act(() => result.current.form.set(pipePath.bends[0], bend));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "e1")).toMatchObject({ bends: [bend] });
    });

    it("should throw when the element is not in the schematic", async () => {
      const schem = await createTestSchematic(proj.key);
      const Form = (): ReactElement => {
        Schematic.useConfigForm({ key: schem.key, elKey: "ghost" });
        return <div />;
      };
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          <Wrapper>
            <Errors.SuspenseBoundary
              loading={null}
              FallbackComponent={({ error }) => (
                <div data-testid="error">{error.message}</div>
              )}
            >
              <Form />
            </Errors.SuspenseBoundary>
          </Wrapper>,
          { onCaughtError: () => {} },
        );
      });
      await waitFor(() =>
        expect(utils.getByTestId("error").textContent).toBe(
          "Schematic element ghost not found",
        ),
      );
    });

    describe("on a tank's nozzles", () => {
      const NOZZLES: Record<string, schematic.Nozzle> = {
        n: { edge: "left", at: 0.3, blind: true },
        p: { edge: "right", at: 0.5, blind: false },
      };

      /** createNozzled creates a tank whose nozzle p holds a pipe and whose blind
       * nozzle n holds none. */
      const createNozzled = async (): Promise<schematic.Schematic> =>
        await client.schematics.create({
          project: proj.key,
          name: "nozzles",
          nodes: [
            {
              key: "n1",
              position: { x: 0, y: 0 },
              config: { variant: "tank", nozzles: NOZZLES },
            },
            { key: "n2", position: { x: 300, y: 0 }, config: { variant: "tank" } },
          ],
          edges: [
            {
              key: "e1",
              source: { node: "n1", param: "p" },
              target: { node: "n2", param: "7" },
              config: { variant: "pipe" },
            },
          ],
        });

      const storedNozzles = async (
        key: schematic.Key,
      ): Promise<Record<string, schematic.Nozzle>> => {
        const config = await fetchStoredConfig(key, "n1");
        if (config.variant !== "tank") throw new Error("expected a tank");
        return config.nozzles;
      };

      /** Properties shows the tank's form, as the Console's properties panel does. */
      const Properties = ({ schematicKey }: { schematicKey: string }): ReactElement => {
        const { form } = Schematic.useConfigForm({ key: schematicKey, elKey: "n1" });
        const { Form: TankForm } = Schematic.ELEMENT_REGISTRY.tank;
        return (
          <Form.Form<typeof Schematic.elementConfigZ> {...form}>
            <TankForm schematicKey={schematicKey} />
          </Form.Form>
        );
      };

      it("should take away a nozzle that holds no pipe once Properties turns its blind off, in one undo step", async () => {
        const schem = await createNozzled();
        const utils = await renderSuspendable(
          <Properties schematicKey={schem.key} />,
          Wrapper,
        );
        // The nozzles list by side: n on the left, then p on the right.
        const [blindN, blindP] = await within(utils.container).findAllByRole(
          "checkbox",
        );
        expect(blindP).toBeDefined();
        fireEvent.click(blindN);
        await waitFor(async () =>
          expect(await storedNozzles(schem.key)).toEqual({ p: NOZZLES.p }),
        );
        await act(async () => {
          expect(await client.schematics.undo(schem.key)).toBe(true);
        });
        await waitFor(async () =>
          expect(await storedNozzles(schem.key)).toEqual(NOZZLES),
        );
      });

      it("should set only the nozzle that Properties edits", async () => {
        const schem = await createNozzled();
        const utils = await renderSuspendable(
          <Properties schematicKey={schem.key} />,
          Wrapper,
        );
        const send = spyOnSend(client);
        const [, blindP] = await within(utils.container).findAllByRole("checkbox");
        fireEvent.click(blindP);
        await waitFor(async () =>
          expect((await storedNozzles(schem.key)).p).toEqual({
            ...NOZZLES.p,
            blind: true,
          }),
        );
        const [, req] =
          send.mock.calls.find(([target]) => target === "/schematic/dispatch") ?? [];
        expect(req).toMatchObject({
          actions: [
            { type: "set", set: { path: ["nodes", "n1", "config", "nozzles", "p"] } },
          ],
        });
      });

      it("should send only its own action for a Properties edit that takes nothing away", async () => {
        const schem = await createNozzled();
        const { result } = await renderForm(schem.key);
        const send = spyOnSend(client);
        const nozzles = { ...NOZZLES, p: { ...NOZZLES.p, ends: "welded" as const } };
        act(() => result.current.form.set(path.nozzles, nozzles));
        await act(async () => expect(await result.current.flush()).toBe(true));
        const [, req] =
          send.mock.calls.find(([target]) => target === "/schematic/dispatch") ?? [];
        expect(req).toMatchObject({
          actions: [
            { type: "set", set: { path: ["nodes", "n1", "config", "nozzles"] } },
          ],
        });
        const fresh = createTestClient();
        const stored = await fresh.schematics.retrieve({ key: schem.key });
        expect(stored.edges.map(({ key }) => key)).toEqual(["e1"]);
        expect(await storedNozzles(schem.key)).toEqual(nozzles);
      });
    });

    it("should edit the new element when the element key changes", async () => {
      const schem = await createTestSchematic(proj.key);
      const { result, rerender } = await renderForm(schem.key);
      rerender({ elKey: "n2" });
      act(() => result.current.form.set(path.scaleVisible, true));
      await act(async () => expect(await result.current.flush()).toBe(true));
      expect(await fetchStoredConfig(schem.key, "n2")).toMatchObject({
        scaleVisible: true,
      });
      expect(await fetchStoredConfig(schem.key, "n1")).toMatchObject({
        scaleVisible: false,
      });
    });
  });
});

describe("inheritedColor", () => {
  it("should return the stroke color of a symbol", () => {
    const tank = schematic.elementConfigZ.parse({
      variant: "tank",
      strokeColor: { type: "fixed", value: "#0000ff" },
    });
    expect(Schematic.inheritedColor(tank)).toEqual({
      type: "fixed",
      value: [0, 0, 255, 255],
    });
  });

  it("should return undefined for a symbol with no stroke", () => {
    const tank = schematic.elementConfigZ.parse({ variant: "tank" });
    expect(Schematic.inheritedColor(tank)).toBeUndefined();
    expect(Schematic.inheritedColor(undefined)).toBeUndefined();
  });
});

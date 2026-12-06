// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid, xy } from "@synnaxlabs/x";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import type {
  ClipboardEvent as ReactClipboardEvent,
  FC,
  PropsWithChildren,
  ReactElement,
} from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import { createAsyncSynnaxWrapper } from "@/testutil";

// preventDefault is a vi.fn() mock here, so passing it to expect() loses no
// `this` binding — the unbound-method warning does not apply.
/* eslint-disable @typescript-eslint/unbound-method */

const createDataTransfer = (initial: Record<string, string> = {}): DataTransfer => {
  const store: Record<string, string> = { ...initial };
  return {
    getData: (type: string) => store[type] ?? "",
    setData: (type: string, value: string) => {
      store[type] = value;
    },
  } as unknown as DataTransfer;
};

const createClipboardEvent = (
  data: DataTransfer,
): ReactClipboardEvent<HTMLDivElement> =>
  ({
    clipboardData: data,
    preventDefault: vi.fn(),
  }) as unknown as ReactClipboardEvent<HTMLDivElement>;

const MIME = "web application/synnax-schematic+json";

const client = createTestClient();

const tank = (label: string) => ({ variant: "tank" as const, label: { label } });

const createSchematicWithGraph = async (): Promise<schematic.Schematic> => {
  const proj = await client.projects.create({
    name: `project_${uuid.create()}`,
  });
  return await client.schematics.create({
    project: proj.key,
    name: `schem_${uuid.create()}`,
    nodes: [
      { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump") },
      { key: "n2", position: { x: 100, y: 100 }, config: tank("Valve") },
      { key: "n3", position: { x: 200, y: 200 }, config: tank("Tank") },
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
};

// Populates the Flux store with the schematic at `key`. Uses a single-hook
// bootstrap component so the suspending `useEnsure` is not followed by
// additional hooks — that shape trips a React 19 concurrent-replay warning.
const loadSchematic = async (
  Wrapper: FC<PropsWithChildren>,
  key: string,
): Promise<void> => {
  const Bootstrap = (): ReactElement => {
    Schematic.useEnsure({ key });
    return <div data-testid="loaded" />;
  };
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(
      <Wrapper>
        <Errors.SuspenseBoundary loading={null}>
          <Bootstrap />
        </Errors.SuspenseBoundary>
      </Wrapper>,
    );
  });
  await utils.findByTestId("loaded");
};

const scoped = (Wrapper: FC<PropsWithChildren>, key: string): FC<PropsWithChildren> => {
  const Scoped: FC<PropsWithChildren> = ({ children }) => (
    <Wrapper>
      <Schematic.Scope.Provider value={key}>{children}</Schematic.Scope.Provider>
    </Wrapper>
  );
  Scoped.displayName = "ScopedWrapper";
  return Scoped;
};

const copyAndPaste = async (
  clipboard: ReturnType<typeof Schematic.useClipboard>,
): Promise<void> => {
  const copyData = createDataTransfer();
  act(() => clipboard.onCopy(createClipboardEvent(copyData), xy.ZERO));
  const raw = copyData.getData(MIME);
  expect(raw).not.toBe("");
  const pasteEvent = createClipboardEvent(createDataTransfer({ [MIME]: raw }));
  await act(async () => clipboard.onPaste(pasteEvent, { x: 500, y: 500 }));
};

describe("schematic clipboard", () => {
  describe("useClipboard", () => {
    it("writes the selected nodes and edges with their configs on copy", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => Schematic.useClipboard({ selected: ["n1", "n2", "e1"] }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.onCopy(event, xy.ZERO));

      const raw = data.getData(MIME);
      expect(raw).not.toBe("");
      const payload = JSON.parse(raw);
      expect(payload.nodes.map((n: schematic.Node) => n.key).sort()).toEqual([
        "n1",
        "n2",
      ]);
      expect(payload.edges.map((e: schematic.Edge) => e.key)).toEqual(["e1"]);
      const n1 = payload.nodes.find((n: schematic.Node) => n.key === "n1");
      expect(n1.config).toMatchObject(tank("Pump"));
      expect(payload.edges[0].config).toEqual({
        variant: "pipe",
        bends: [],
        segments: [],
        strokeWidth: 2,
        label: { text: "", level: "small", positions: [] },
      });
      // Centroid of n1 (0,0) and n2 (100,100) = (50,50).
      expect(payload.anchor).toEqual({ x: 50, y: 50 });
      expect(event.preventDefault).toHaveBeenCalled();
    });

    it("does nothing on copy when nothing is selected", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(() => Schematic.useClipboard({ selected: [] }), {
        wrapper: scoped(Wrapper, schem.key),
      });

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.onCopy(event, xy.ZERO));

      expect(data.getData(MIME)).toBe("");
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    it("removes the cut nodes and edges from the schematic on cut", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["n1", "n2", "e1"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
          edges: Schematic.useAllEdges({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      await act(async () => {
        result.current.clipboard.onCut(event, xy.ZERO);
      });

      expect(data.getData(MIME)).not.toBe("");
      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key)).toEqual(["n3"]),
      );
      expect(result.current.edges).toHaveLength(0);
      expect(event.preventDefault).toHaveBeenCalled();
    });

    it("does nothing on cut when nothing is selected", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: [] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.clipboard.onCut(event, xy.ZERO));

      expect(data.getData(MIME)).toBe("");
      expect(result.current.nodes).toHaveLength(3);
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    // Chain n1 -e1-> n2 -e2-> n3 for cut tests that leave connected edges
    // unselected. Cut must remove those edges so no dangling edge persists.
    const createChainSchematic = async (): Promise<schematic.Schematic> => {
      const proj = await client.projects.create({
        name: `project_${uuid.create()}`,
      });
      return await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump") },
          { key: "n2", position: { x: 100, y: 100 }, config: tank("Valve") },
          { key: "n3", position: { x: 200, y: 200 }, config: tank("Tank") },
        ],
        edges: [
          {
            key: "e1",
            source: { node: "n1", param: "out" },
            target: { node: "n2", param: "in" },
            config: { variant: "pipe" },
          },
          {
            key: "e2",
            source: { node: "n2", param: "out" },
            target: { node: "n3", param: "in" },
            config: { variant: "pipe" },
          },
        ],
      });
    };

    const setupChain = async (selected: string[], onCut?: (keys: string[]) => void) => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createChainSchematic();
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected, onCut }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
          edges: Schematic.useAllEdges({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      return result;
    };

    it("closes up the line through a cut middle node", async () => {
      const result = await setupChain(["n2"]);

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      await act(async () => {
        result.current.clipboard.onCut(event, xy.ZERO);
      });

      // The clipboard payload carries only the selection.
      const payload = JSON.parse(data.getData(MIME));
      expect(payload.nodes.map((n: schematic.Node) => n.key)).toEqual(["n2"]);
      expect(payload.edges).toHaveLength(0);
      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key).sort()).toEqual(["n1", "n3"]),
      );
      expect(result.current.edges).toMatchObject([
        { key: "e1", source: { node: "n1", param: "out" }, target: { node: "n3" } },
      ]);
    });

    it("keeps edges not connected to the cut node", async () => {
      const result = await setupChain(["n1"]);

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      await act(async () => {
        result.current.clipboard.onCut(event, xy.ZERO);
      });

      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key).sort()).toEqual(["n2", "n3"]),
      );
      expect(result.current.edges.map((e) => e.key)).toEqual(["e2"]);
    });

    it("reports the surviving selection to onCut", async () => {
      const onCut = vi.fn();
      const result = await setupChain(["n2"], onCut);

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      await act(async () => {
        result.current.clipboard.onCut(event, xy.ZERO);
      });

      expect(onCut).toHaveBeenCalledWith([]);
    });

    it("cuts an edge alone without touching its endpoint nodes", async () => {
      const result = await setupChain(["e1"]);

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      await act(async () => {
        result.current.clipboard.onCut(event, xy.ZERO);
      });

      await waitFor(() =>
        expect(result.current.edges.map((e) => e.key)).toEqual(["e2"]),
      );
      expect(result.current.nodes).toHaveLength(3);
    });

    it("pastes copied nodes and edges with fresh keys at the cursor offset", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const onPaste = vi.fn();
      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({
            selected: ["n1", "n2", "e1"],
            onPaste,
          }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
          edges: Schematic.useAllEdges({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const copyData = createDataTransfer();
      act(() =>
        result.current.clipboard.onCopy(createClipboardEvent(copyData), xy.ZERO),
      );
      const raw = copyData.getData(MIME);
      expect(raw).not.toBe("");

      // Paste at (200, 200): centroid was (50, 50), so offset is (150, 150).
      const pasteEvent = createClipboardEvent(createDataTransfer({ [MIME]: raw }));
      await act(async () => {
        result.current.clipboard.onPaste(pasteEvent, { x: 200, y: 200 });
      });

      await waitFor(() => expect(result.current.nodes).toHaveLength(5));

      const newNodes = result.current.nodes.filter(
        (n) => !["n1", "n2", "n3"].includes(n.key),
      );
      expect(newNodes).toHaveLength(2);
      expect(new Set(result.current.nodes.map((n) => n.key)).size).toBe(5);

      const newPositions = newNodes
        .map((n) => `${n.position.x},${n.position.y}`)
        .sort();
      expect(newPositions).toEqual(["150,150", "250,250"]);

      const pastedEdges = result.current.edges.filter((e) => e.key !== "e1");
      expect(pastedEdges).toHaveLength(1);

      expect(onPaste).toHaveBeenCalledTimes(1);
      expect([...(onPaste.mock.calls[0][0] as string[])].sort()).toEqual(
        [...newNodes.map((n) => n.key), pastedEdges[0].key].sort(),
      );
      expect(pasteEvent.preventDefault).toHaveBeenCalled();
    });

    it("pastes a copy of a keyed valve with no control key", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({ name: `project_${uuid.create()}` });
      const controlKeys = [{ function: 1, shifted: false, node: "v1" }];
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          {
            key: "v1",
            position: { x: 0, y: 0 },
            config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
          },
        ],
        controlKeys,
      });
      expect(schem.controlKeys).toEqual(controlKeys);
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["v1"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
          keys: Schematic.useControlKeys(),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(2));
      expect(result.current.keys).toEqual(controlKeys);
      await waitFor(async () => {
        const stored = await client.schematics.retrieve({ key: schem.key });
        expect(stored.nodes).toHaveLength(2);
        expect(stored.controlKeys).toEqual(controlKeys);
      });
    });

    it("pastes a copy of a locked node unlocked", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({ name: `project_${uuid.create()}` });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), locked: true },
        ],
        edges: [],
      });
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["n1"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(2));
      expect(result.current.nodes.map((n) => n.locked)).toEqual([true, false]);
    });

    it("copies the items a lock holds on cut but leaves them in place", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({ name: `project_${uuid.create()}` });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          {
            key: "g1",
            position: { x: -20, y: -40 },
            locked: true,
            config: { variant: "group_box" },
          },
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), parent: "g1" },
          {
            key: "n2",
            position: { x: 100, y: 0 },
            config: tank("Valve"),
            parent: "g1",
          },
          { key: "n3", position: { x: 300, y: 0 }, config: tank("Tank") },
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
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({
            selected: ["g1", "n1", "n2", "e1", "n3"],
          }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
          edges: Schematic.useAllEdges({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const data = createDataTransfer();
      await act(async () => {
        result.current.clipboard.onCut(createClipboardEvent(data), xy.ZERO);
      });

      expect(JSON.parse(data.getData(MIME)).nodes).toHaveLength(4);
      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key)).toEqual(["g1", "n1", "n2"]),
      );
      expect(result.current.edges.map((e) => e.key)).toEqual(["e1"]);
    });

    it("moves the corners of a pasted pipe by the paste offset", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({ name: `project_${uuid.create()}` });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump") },
          { key: "n2", position: { x: 100, y: 100 }, config: tank("Valve") },
        ],
        edges: [
          {
            key: "e1",
            source: { node: "n1", param: "out" },
            target: { node: "n2", param: "in" },
            config: { variant: "pipe", bends: [{ x: 60, y: 20 }] },
          },
        ],
      });
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["n1", "n2", "e1"] }),
          edges: Schematic.useAllEdges({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      // The centroid is (50, 50), so a paste at (500, 500) moves by (450, 450).
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.edges).toHaveLength(2));
      const pasted = result.current.edges.find((e) => e.key !== "e1");
      expect(pasted?.config.bends).toEqual([{ x: 510, y: 470 }]);
    });

    it("remaps a pasted node's parent onto the pasted group", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({
        name: `project_${uuid.create()}`,
      });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          {
            key: "g1",
            position: { x: -30, y: -30 },
            zIndex: -1,
            config: { variant: "group_box" },
          },
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), parent: "g1" },
          {
            key: "n2",
            position: { x: 100, y: 100 },
            config: tank("Valve"),
            parent: "g1",
          },
        ],
        edges: [],
      });
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["g1", "n1", "n2"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(6));

      const pasted = result.current.nodes.slice(3);
      const pastedGroup = pasted.find((n) => n.config.variant === "group_box");
      assert(pastedGroup != null);
      expect(pastedGroup.parent).toBeUndefined();
      const members = pasted.filter((n) => n !== pastedGroup);
      expect(members.map((n) => n.parent)).toEqual([pastedGroup.key, pastedGroup.key]);
    });

    it("clears the parent of a node pasted without its group", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const proj = await client.projects.create({
        name: `project_${uuid.create()}`,
      });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          { key: "g1", position: { x: 0, y: 0 }, config: { variant: "group_box" } },
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), parent: "g1" },
        ],
        edges: [],
      });
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["n1"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(3));
      expect(result.current.nodes[2]).not.toHaveProperty("parent");
    });

    it("drops a named color that the Core no longer holds from a pasted node", async () => {
      const [kept, deleted] = await client.colors.create([
        { name: `kept_${uuid.create()}`, light: "#00ff00" },
        { name: `deleted_${uuid.create()}`, light: "#ff0000" },
      ]);
      const proj = await client.projects.create({ name: `project_${uuid.create()}` });
      const schem = await client.schematics.create({
        project: proj.key,
        name: `schem_${uuid.create()}`,
        nodes: [
          {
            key: "n1",
            position: { x: 0, y: 0 },
            config: {
              ...tank("Tank"),
              strokeColor: { type: "named", key: kept.key },
              fillColor: { type: "named", key: deleted.key },
            },
          },
        ],
        edges: [],
      });
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      await loadSchematic(Wrapper, schem.key);
      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: ["n1"] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );
      const copyData = createDataTransfer();
      act(() =>
        result.current.clipboard.onCopy(createClipboardEvent(copyData), xy.ZERO),
      );
      await client.colors.delete(deleted.key);
      const pasteEvent = createClipboardEvent(
        createDataTransfer({ [MIME]: copyData.getData(MIME) }),
      );
      await act(async () => result.current.clipboard.onPaste(pasteEvent, xy.ZERO));
      await waitFor(() => expect(result.current.nodes).toHaveLength(2));
      const pasted = result.current.nodes.find((n) => n.key !== "n1");
      assert(pasted?.config.variant === "tank");
      expect(pasted.config.strokeColor).toEqual({ type: "named", key: kept.key });
      expect(pasted.config.fillColor).toBeUndefined();
    });

    it("does nothing when the clipboard has no Synnax payload", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: [] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const event = createClipboardEvent(createDataTransfer());
      await act(async () => {
        result.current.clipboard.onPaste(event, xy.ZERO);
      });
      expect(result.current.nodes.map((n) => n.key)).toEqual(["n1", "n2", "n3"]);
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    it("ignores a payload from a Console that kept configs apart", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const schem = await createSchematicWithGraph();
      await loadSchematic(Wrapper, schem.key);

      const { result } = renderHook(
        () => ({
          clipboard: Schematic.useClipboard({ selected: [] }),
          nodes: Schematic.useAllNodes({ key: schem.key }),
        }),
        { wrapper: scoped(Wrapper, schem.key) },
      );

      const event = createClipboardEvent(
        createDataTransfer({
          [MIME]: JSON.stringify({
            version: 1,
            nodes: [{ key: "old", position: { x: 0, y: 0 } }],
            edges: [],
            configs: { old: { variant: "value" } },
            anchor: { x: 0, y: 0 },
          }),
        }),
      );
      await act(async () => {
        result.current.clipboard.onPaste(event, xy.ZERO);
      });
      expect(result.current.nodes.map((n) => n.key)).toEqual(["n1", "n2", "n3"]);
      expect(event.preventDefault).not.toHaveBeenCalled();
    });
  });
});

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
import { act, renderHook, waitFor } from "@testing-library/react";
import type {
  ClipboardEvent as ReactClipboardEvent,
  FC,
  PropsWithChildren,
} from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Schematic } from "@/schematic";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";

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

const pipe = (
  key: string,
  source: string,
  target: string,
): NonNullable<schematic.New["edges"]>[number] => ({
  key,
  source: { node: source, param: "out" },
  target: { node: target, param: "in" },
  config: { variant: "pipe" },
});

const GRAPH: Pick<schematic.New, "nodes" | "edges"> = {
  nodes: [
    { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump") },
    { key: "n2", position: { x: 100, y: 100 }, config: tank("Valve") },
    { key: "n3", position: { x: 200, y: 200 }, config: tank("Tank") },
  ],
  edges: [pipe("e1", "n1", "n2")],
};

const createSchematic = async (
  graph: Pick<schematic.New, "nodes" | "edges"> = GRAPH,
): Promise<schematic.Schematic> => {
  const proj = await client.projects.create({ name: `project_${uuid.create()}` });
  return await client.schematics.create({
    project: proj.key,
    name: `schem_${uuid.create()}`,
    ...graph,
  });
};

// Populates the Flux store with the schematic at `key`.
const loadSchematic = async (
  Wrapper: FC<PropsWithChildren>,
  key: string,
): Promise<void> => {
  await renderResolved(() => Schematic.useEnsure({ key }), Wrapper);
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

// Loads the schematic and renders its clipboard with its nodes and edges.
const renderClipboard = async (
  schem: schematic.Schematic,
  params: Schematic.UseClipboardParams,
) => {
  const Wrapper = await createAsyncSynnaxWrapper({ client });
  await loadSchematic(Wrapper, schem.key);
  return renderHook(
    () => ({
      clipboard: Schematic.useClipboard(params),
      nodes: Schematic.useAllNodes({ key: schem.key }),
      edges: Schematic.useAllEdges({ key: schem.key }),
    }),
    { wrapper: scoped(Wrapper, schem.key) },
  ).result;
};

const cut = async (
  clipboard: ReturnType<typeof Schematic.useClipboard>,
): Promise<{ data: DataTransfer; event: ReactClipboardEvent<HTMLDivElement> }> => {
  const data = createDataTransfer();
  const event = createClipboardEvent(data);
  await act(async () => {
    clipboard.onCut(event, xy.ZERO);
  });
  return { data, event };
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
      const e = pipe("e1", "n1", "n2");
      const live = {
        states: [{ key: "rate", source: { type: "local" as const, value: -40 } }],
        glow: "flowing" as const,
        stalenessTimeout: 8000000000,
      };
      const schem = await createSchematic({
        ...GRAPH,
        edges: [{ ...e, config: { variant: "pipe", ...live } }],
      });
      const result = await renderClipboard(schem, { selected: ["n1", "n2", "e1"] });
      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.clipboard.onCopy(event, xy.ZERO));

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
        ...live,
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
      const result = await renderClipboard(await createSchematic(), { selected: [] });
      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.clipboard.onCopy(event, xy.ZERO));

      expect(data.getData(MIME)).toBe("");
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    it("removes the cut nodes and edges from the schematic on cut", async () => {
      const result = await renderClipboard(await createSchematic(), {
        selected: ["n1", "n2", "e1"],
      });

      const { data, event } = await cut(result.current.clipboard);

      expect(data.getData(MIME)).not.toBe("");
      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key)).toEqual(["n3"]),
      );
      expect(result.current.edges).toHaveLength(0);
      expect(event.preventDefault).toHaveBeenCalled();
    });

    it("does nothing on cut when nothing is selected", async () => {
      const result = await renderClipboard(await createSchematic(), { selected: [] });

      const data = createDataTransfer();
      const event = createClipboardEvent(data);
      act(() => result.current.clipboard.onCut(event, xy.ZERO));

      expect(data.getData(MIME)).toBe("");
      expect(result.current.nodes).toHaveLength(3);
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    // Chain n1 -e1-> n2 -e2-> n3 for cut tests that leave connected edges
    // unselected. Cut must remove those edges so no dangling edge persists.
    const setupChain = async (selected: string[], onCut?: (keys: string[]) => void) =>
      await renderClipboard(
        await createSchematic({
          nodes: GRAPH.nodes,
          edges: [pipe("e1", "n1", "n2"), pipe("e2", "n2", "n3")],
        }),
        { selected, onCut },
      );

    it("closes up the line through a cut middle node", async () => {
      const result = await setupChain(["n2"]);

      const { data } = await cut(result.current.clipboard);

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

      await cut(result.current.clipboard);

      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key).sort()).toEqual(["n2", "n3"]),
      );
      expect(result.current.edges.map((e) => e.key)).toEqual(["e2"]);
    });

    it("reports the surviving selection to onCut", async () => {
      const onCut = vi.fn();
      const result = await setupChain(["n2"], onCut);

      await cut(result.current.clipboard);

      expect(onCut).toHaveBeenCalledWith([]);
    });

    it("cuts an edge alone without touching its endpoint nodes", async () => {
      const result = await setupChain(["e1"]);

      await cut(result.current.clipboard);

      await waitFor(() =>
        expect(result.current.edges.map((e) => e.key)).toEqual(["e2"]),
      );
      expect(result.current.nodes).toHaveLength(3);
    });

    it("pastes copied nodes and edges with fresh keys at the cursor offset", async () => {
      const onPaste = vi.fn();
      const result = await renderClipboard(await createSchematic(), {
        selected: ["n1", "n2", "e1"],
        onPaste,
      });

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

    it("pastes a copy of a locked node unlocked", async () => {
      const schem = await createSchematic({
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), locked: true },
        ],
        edges: [],
      });
      const result = await renderClipboard(schem, { selected: ["n1"] });
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(2));
      expect(result.current.nodes.map((n) => n.locked)).toEqual([true, false]);
    });

    it("copies the items a lock holds on cut but leaves them in place", async () => {
      const schem = await createSchematic({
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
        edges: [pipe("e1", "n1", "n2")],
      });
      const result = await renderClipboard(schem, {
        selected: ["g1", "n1", "n2", "e1", "n3"],
      });

      const { data } = await cut(result.current.clipboard);

      expect(JSON.parse(data.getData(MIME)).nodes).toHaveLength(4);
      await waitFor(() =>
        expect(result.current.nodes.map((n) => n.key)).toEqual(["g1", "n1", "n2"]),
      );
      expect(result.current.edges.map((e) => e.key)).toEqual(["e1"]);
    });

    it("moves the corners of a pasted pipe by the paste offset", async () => {
      const schem = await createSchematic({
        nodes: [
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump") },
          { key: "n2", position: { x: 100, y: 100 }, config: tank("Valve") },
        ],
        edges: [
          {
            ...pipe("e1", "n1", "n2"),
            config: { variant: "pipe", bends: [{ x: 60, y: 20 }] },
          },
        ],
      });
      const result = await renderClipboard(schem, { selected: ["n1", "n2", "e1"] });
      // The centroid is (50, 50), so a paste at (500, 500) moves by (450, 450).
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.edges).toHaveLength(2));
      const pasted = result.current.edges.find((e) => e.key !== "e1");
      expect(pasted?.config.bends).toEqual([{ x: 510, y: 470 }]);
    });

    it("remaps a pasted node's parent onto the pasted group", async () => {
      const schem = await createSchematic({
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
      const result = await renderClipboard(schem, { selected: ["g1", "n1", "n2"] });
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
      const schem = await createSchematic({
        nodes: [
          { key: "g1", position: { x: 0, y: 0 }, config: { variant: "group_box" } },
          { key: "n1", position: { x: 0, y: 0 }, config: tank("Pump"), parent: "g1" },
        ],
        edges: [],
      });
      const result = await renderClipboard(schem, { selected: ["n1"] });
      await copyAndPaste(result.current.clipboard);
      await waitFor(() => expect(result.current.nodes).toHaveLength(3));
      expect(result.current.nodes[2]).not.toHaveProperty("parent");
    });

    describe("in a container", () => {
      const CONTAINER: NonNullable<schematic.New["nodes"]>[number] = {
        key: "c",
        position: { x: 0, y: 0 },
        zIndex: -1,
        config: {
          variant: "group_box",
          wall: {
            kind: "sealed",
            outline: { type: "builtin", name: "outline_can" },
            dimensions: { width: 300, height: 200 },
          },
        },
      };
      const sizeOf = () => ({ width: 20, height: 20 });

      it.each([
        {
          name: "in the container whose wall holds it",
          offset: { x: 30, y: 30 },
          parent: "c",
        },
        {
          name: "in no container when it lands outside every wall",
          offset: { x: 400, y: 0 },
          parent: undefined,
        },
      ])("should put a duplicate $name", async ({ offset, parent }) => {
        const schem = await createSchematic({
          nodes: [
            CONTAINER,
            {
              key: "n1",
              position: { x: 40, y: 40 },
              config: tank("Pump"),
              parent: "c",
            },
          ],
          edges: [],
        });
        const result = await renderClipboard(schem, { selected: ["n1"], sizeOf });
        act(() => {
          result.current.clipboard.duplicate(offset);
        });
        await waitFor(() => expect(result.current.nodes).toHaveLength(3));
        expect(result.current.nodes[2].parent).toBe(parent);
      });

      it("should put a pasted node with no size in the container that holds its top left", async () => {
        const wide = {
          ...CONTAINER,
          config: {
            ...CONTAINER.config,
            wall: {
              kind: "sealed" as const,
              outline: { type: "builtin" as const, name: "outline_can" },
              dimensions: { width: 1000, height: 1000 },
            },
          },
        };
        const schem = await createSchematic({
          nodes: [
            wide,
            { key: "n1", position: { x: 40, y: 40 }, config: tank("Pump") },
          ],
          edges: [],
        });
        const result = await renderClipboard(schem, {
          selected: ["n1"],
          sizeOf: () => null,
        });
        await copyAndPaste(result.current.clipboard);
        await waitFor(() => expect(result.current.nodes).toHaveLength(3));
        expect(result.current.nodes[2].parent).toBe("c");
      });
    });

    it("drops a named color that the Core no longer holds from a pasted node", async () => {
      const [kept, deleted] = await client.colors.create([
        { name: `kept_${uuid.create()}`, light: "#00ff00" },
        { name: `deleted_${uuid.create()}`, light: "#ff0000" },
      ]);
      const schem = await createSchematic({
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
      const result = await renderClipboard(schem, { selected: ["n1"] });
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
      const result = await renderClipboard(await createSchematic(), { selected: [] });

      const event = createClipboardEvent(createDataTransfer());
      await act(async () => {
        result.current.clipboard.onPaste(event, xy.ZERO);
      });
      expect(result.current.nodes.map((n) => n.key)).toEqual(["n1", "n2", "n3"]);
      expect(event.preventDefault).not.toHaveBeenCalled();
    });

    it("ignores a payload from a Console that kept configs apart", async () => {
      const result = await renderClipboard(await createSchematic(), { selected: [] });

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

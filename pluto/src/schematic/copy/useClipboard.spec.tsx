// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { project, schematic, type Synnax, text } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Status } from "@synnaxlabs/lyra/status";
import { DataType, uuid, xy } from "@synnaxlabs/x";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import type { ClipboardEvent, FC, PropsWithChildren } from "react";
import { afterEach, assert, describe, expect, it, onTestFinished, vi } from "vitest";

import { Schematic } from "@/schematic";
import { Copy } from "@/schematic/copy";
import { createAsyncSynnaxWrapper, renderResolved, stubPasteRefused } from "@/testutil";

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

const createClipboardEvent = (data: DataTransfer): ClipboardEvent<HTMLDivElement> =>
  ({
    clipboardData: data,
    preventDefault: vi.fn(),
  }) as unknown as ClipboardEvent<HTMLDivElement>;

const MIME = "web application/synnax-schematic+json";

const client = createTestClient();

const tank = (name: string) => ({ name, config: { variant: "tank" as const } });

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
    { key: "n1", position: { x: 0, y: 0 }, ...tank("Pump") },
    { key: "n2", position: { x: 100, y: 100 }, ...tank("Valve") },
    { key: "n3", position: { x: 200, y: 200 }, ...tank("Tank") },
  ],
  edges: [pipe("e1", "n1", "n2")],
};

const createSchematic = async (
  graph: Pick<schematic.New, "nodes" | "edges"> = GRAPH,
  project?: project.Key,
): Promise<schematic.Schematic> => {
  if (project == null)
    project = (await client.projects.create({ name: `project_${uuid.create()}` })).key;
  return await client.schematics.create({
    project,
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

interface RenderParams extends Partial<Omit<Copy.UseClipboardParams, "selected">> {
  selected: string[];
  /** Defaults to a client that can do everything. */
  as?: Synnax;
}

// Loads the schematic and renders its clipboard with its nodes and edges.
const renderClipboard = async (
  schem: schematic.Schematic,
  { selected, as = client, ...rest }: RenderParams,
) => {
  const Wrapper = await createAsyncSynnaxWrapper({ client: as });
  await loadSchematic(Wrapper, schem.key);
  const params: Copy.UseClipboardParams = {
    selected: { current: selected },
    onSelect: vi.fn(),
    sizeOf: () => null,
    boxOf: () => null,
    ...rest,
  };
  return renderHook(
    () => ({
      clipboard: Copy.useClipboard(params),
      nodes: Schematic.useAllNodes({ key: schem.key }),
      edges: Schematic.useAllEdges({ key: schem.key }),
      notifications: Status.useNotifications(),
    }),
    { wrapper: scoped(Wrapper, schem.key) },
  ).result;
};

const cut = async (
  clipboard: Copy.UseClipboardReturn,
): Promise<{ data: DataTransfer; event: ClipboardEvent<HTMLDivElement> }> => {
  const data = createDataTransfer();
  const event = createClipboardEvent(data);
  await act(async () => {
    clipboard.onCut(event, xy.ZERO);
  });
  return { data, event };
};

describe("useClipboard", () => {
  it("writes the selected nodes and edges with their configs on copy", async () => {
    const e = pipe("e1", "n1", "n2");
    const live = {
      states: [{ key: "flow", source: { type: "local" as const, value: -40 } }],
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
    expect(n1).toMatchObject(tank("Pump"));
    expect(payload.edges[0].config).toEqual({
      ...live,
      variant: "pipe",
      bends: [],
      segments: [],
      strokeWidth: 2,
      label: schematic.pipeEdgeConfigZ.parse({ variant: "pipe" }).label,
    });
    // Centroid of n1 (0,0) and n2 (100,100) = (50,50).
    expect(payload.anchor).toEqual({ x: 50, y: 50 });
    // A v0.62 Console cannot paste a payload without it.
    expect(payload.configs).toEqual({});
    expect(data.getData("text/plain")).toBe("2 nodes, 1 edge");
    expect(event.preventDefault).toHaveBeenCalled();
  });

  describe("with nothing to write", () => {
    afterEach(() => {
      vi.restoreAllMocks();
    });

    it.each([
      { name: "nothing is selected", selected: [] },
      { name: "the selection is not in the schematic", selected: ["gone"] },
      { name: "the person selects text", selected: ["n1"], text: "selected text" },
    ])("leaves a copy and a cut to the browser when $name", async (params) => {
      const { text, ...rest } = params;
      const onSelect = vi.fn();
      const result = await renderClipboard(await createSchematic(), {
        ...rest,
        onSelect,
      });
      if (text != null)
        vi.spyOn(window, "getSelection").mockReturnValue({
          toString: () => text,
        } as Selection);
      const { clipboard } = result.current;
      for (const handler of [clipboard.onCopy, clipboard.onCut]) {
        const data = createDataTransfer();
        const event = createClipboardEvent(data);
        act(() => handler(event, xy.ZERO));
        expect(data.getData(MIME)).toBe("");
        expect(event.preventDefault).not.toHaveBeenCalled();
      }
      expect(onSelect).not.toHaveBeenCalled();
    });
  });

  it("removes the cut nodes and edges from the schematic on cut", async () => {
    const result = await renderClipboard(await createSchematic(), {
      selected: ["n1", "n2", "e1"],
    });

    const { data, event } = await cut(result.current.clipboard);

    expect(data.getData(MIME)).not.toBe("");
    await waitFor(() => expect(result.current.nodes.map((n) => n.key)).toEqual(["n3"]));
    expect(result.current.edges).toHaveLength(0);
    expect(event.preventDefault).toHaveBeenCalled();
  });

  // Chain n1 -e1-> n2 -e2-> n3 for cut tests that leave connected edges
  // unselected. Cut must remove those edges so no dangling edge persists.
  const setupChain = async (
    selected: string[],
    onSelect: (keys: string[]) => void = vi.fn(),
  ) =>
    await renderClipboard(
      await createSchematic({
        nodes: GRAPH.nodes,
        edges: [pipe("e1", "n1", "n2"), pipe("e2", "n2", "n3")],
      }),
      { selected, onSelect },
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

  it("selects what a cut leaves of the selection", async () => {
    const onSelect = vi.fn();
    const result = await setupChain(["n2", "gone"], onSelect);

    await cut(result.current.clipboard);

    expect(onSelect).toHaveBeenCalledExactlyOnceWith(["gone"]);
  });

  it("cuts an edge alone without touching its endpoint nodes", async () => {
    const result = await setupChain(["e1"]);

    await cut(result.current.clipboard);

    await waitFor(() => expect(result.current.edges.map((e) => e.key)).toEqual(["e2"]));
    expect(result.current.nodes).toHaveLength(3);
  });

  it("pastes copied nodes and edges with fresh keys at the cursor offset", async () => {
    const onSelect = vi.fn();
    const result = await renderClipboard(await createSchematic(), {
      selected: ["n1", "n2", "e1"],
      onSelect,
    });

    const copyData = createDataTransfer();
    act(() => result.current.clipboard.onCopy(createClipboardEvent(copyData), xy.ZERO));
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

    const newPositions = newNodes.map((n) => `${n.position.x},${n.position.y}`).sort();
    expect(newPositions).toEqual(["150,150", "250,250"]);

    const pastedEdges = result.current.edges.filter((e) => e.key !== "e1");
    expect(pastedEdges).toHaveLength(1);

    expect(onSelect).toHaveBeenCalledTimes(1);
    expect([...(onSelect.mock.calls[0][0] as string[])].sort()).toEqual(
      [...newNodes.map((n) => n.key), pastedEdges[0].key].sort(),
    );
    expect(pasteEvent.preventDefault).toHaveBeenCalled();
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
        { key: "n1", position: { x: 0, y: 0 }, ...tank("Pump"), parent: "g1" },
        {
          key: "n2",
          position: { x: 100, y: 0 },
          ...tank("Valve"),
          parent: "g1",
        },
        { key: "n3", position: { x: 300, y: 0 }, ...tank("Tank") },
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

  it("pastes the last value of a deleted named color", async () => {
    const [kept, deleted] = await client.colors.create([
      { name: `kept_${uuid.create()}`, light: "#00ff00" },
      { name: `deleted_${uuid.create()}`, light: "#ff0000" },
    ]);
    const schem = await createSchematic({
      nodes: [
        {
          key: "n1",
          position: { x: 0, y: 0 },
          name: "Tank",
          config: {
            variant: "tank",
            strokeColor: { type: "named", key: kept.key },
            fillColor: { type: "named", key: deleted.key },
          },
        },
      ],
      edges: [],
    });
    const result = await renderClipboard(schem, { selected: ["n1"] });
    const copyData = createDataTransfer();
    act(() => result.current.clipboard.onCopy(createClipboardEvent(copyData), xy.ZERO));
    await client.colors.delete(deleted.key);
    const pasteEvent = createClipboardEvent(
      createDataTransfer({ [MIME]: copyData.getData(MIME) }),
    );
    await act(async () => result.current.clipboard.onPaste(pasteEvent, xy.ZERO));
    await waitFor(() => expect(result.current.nodes).toHaveLength(2));
    const pasted = result.current.nodes.find((n) => n.key !== "n1");
    assert(pasted?.config.variant === "tank");
    expect(pasted.config.strokeColor).toEqual({ type: "named", key: kept.key });
    expect(pasted.config.fillColor).toEqual({ type: "fixed", value: deleted.light });
  });

  it("pastes the value of a named color of another project", async () => {
    const from = await client.projects.create({ name: `from_${uuid.create()}` });
    const owned = await client.colors.create({
      name: `owned_${uuid.create()}`,
      light: "#ff0000",
      project: from.key,
    });
    const source = await createSchematic(
      {
        nodes: [
          {
            key: "n1",
            position: xy.ZERO,
            config: { variant: "tank", fillColor: { type: "named", key: owned.key } },
          },
        ],
        edges: [],
      },
      from.key,
    );
    const copied = await renderClipboard(source, { selected: ["n1"] });
    const data = createDataTransfer();
    act(() => copied.current.clipboard.onCopy(createClipboardEvent(data), xy.ZERO));
    const schem = await createSchematic({ nodes: [], edges: [] });
    const result = await renderClipboard(schem, { selected: [] });
    const event = createClipboardEvent(
      createDataTransfer({ [MIME]: data.getData(MIME) }),
    );
    await act(async () => result.current.clipboard.onPaste(event, xy.ZERO));
    await waitFor(async () => {
      const saved = await createTestClient().schematics.retrieve(schem.key);
      expect(saved.nodes).toHaveLength(1);
      assert(saved.nodes[0].config.variant === "tank");
      expect(saved.nodes[0].config.fillColor).toEqual({
        type: "fixed",
        value: owned.light,
      });
    });
  });

  it.each([
    { name: "project", otherCore: false },
    // The key names a channel that the target can use, but not the same one.
    { name: "Core", otherCore: true },
  ])("pastes a symbol without the channel of another $name", async ({ otherCore }) => {
    const from = await client.projects.create({ name: `from_${uuid.create()}` });
    const channel = await client.channels.create({
      name: `channel_${uuid.create().replaceAll("-", "_")}`,
      dataType: DataType.UINT8,
      virtual: true,
      project: from.key,
    });
    const button = { variant: "button", commandChannel: channel.key } as const;
    const nodes = [{ key: "n1", position: xy.ZERO, config: button }];
    const source = await createSchematic({ nodes, edges: [] }, from.key);
    const copied = await renderClipboard(source, { selected: ["n1"] });
    const data = createDataTransfer();
    act(() => copied.current.clipboard.onCopy(createClipboardEvent(data), xy.ZERO));
    const payload = JSON.parse(data.getData(MIME));
    const { clusterKey } = (await client.connect()).details;
    const names = { [channel.key]: channel.name };
    expect(payload).toMatchObject({ version: 2, clusterKey, names });
    if (otherCore) payload.clusterKey = uuid.create();

    const into = otherCore ? from.key : undefined;
    const schem = await createSchematic({ nodes: [], edges: [] }, into);
    const result = await renderClipboard(schem, { selected: [] });
    const event = createClipboardEvent(
      createDataTransfer({ [MIME]: JSON.stringify(payload) }),
    );
    await act(async () => result.current.clipboard.onPaste(event, xy.ZERO));
    await waitFor(async () => {
      const saved = await createTestClient().schematics.retrieve(schem.key);
      expect(saved.nodes).toHaveLength(1);
      expect(saved.nodes[0].config).toMatchObject({ ...button, commandChannel: 0 });
    });
    expect(result.current.notifications.statuses).toMatchObject([
      { variant: "warning", message: "Pasted without 1 channel" },
    ]);
  });

  it("names a record that the user cannot read when the Core refuses it", async () => {
    const { key } = await client.projects.create({ name: `project_${uuid.create()}` });
    const channel = await client.channels.create({
      name: `channel_${uuid.create().replaceAll("-", "_")}`,
      dataType: DataType.UINT8,
      virtual: true,
      project: key,
    });
    const editor = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [schematic.resourceID(""), project.resourceID("")],
      actions: ["retrieve", "create", "update"],
    });
    const config = { variant: "button", commandChannel: channel.key } as const;
    const nodes = [{ key: "n1", position: xy.ZERO, config }];
    const source = await createSchematic({ nodes, edges: [] }, key);
    const copied = await renderClipboard(source, { selected: ["n1"], as: editor });
    const data = createDataTransfer();
    act(() => copied.current.clipboard.onCopy(createClipboardEvent(data), xy.ZERO));
    const schem = await createSchematic({ nodes: [], edges: [] }, key);
    const result = await renderClipboard(schem, { selected: [], as: editor });
    const event = createClipboardEvent(data);
    await act(async () => result.current.clipboard.onPaste(event, xy.ZERO));
    await waitFor(() =>
      expect(result.current.notifications.statuses).toMatchObject([
        {
          variant: "error",
          message: "Failed to apply changes",
          description: expect.stringContaining(
            `cannot retrieve channel:${channel.key}`,
          ),
        },
      ]),
    );
    expect((await client.schematics.retrieve(schem.key)).nodes).toEqual([]);
  });

  it("does not warn of the channel of a line that it leaves behind", async () => {
    const line = pipe("e1", "n1", "n2");
    const source = { type: "channel", key: 1 } as const;
    const config = { ...line.config, states: [{ key: "active", source }] };
    const schem = await createSchematic({ nodes: GRAPH.nodes, edges: [] });
    const items = { nodes: schem.nodes?.slice(0, 1), edges: [{ ...line, config }] };
    const payload = JSON.stringify({ version: 2, anchor: xy.ZERO, ...items });
    const result = await renderClipboard(schem, { selected: [] });
    const event = createClipboardEvent(createDataTransfer({ [MIME]: payload }));
    await act(async () => result.current.clipboard.onPaste(event, xy.ZERO));
    await waitFor(() => expect(result.current.nodes).toHaveLength(4));
    expect(result.current.edges).toEqual([]);
    expect(result.current.notifications.statuses).toEqual([]);
  });

  it("pastes nothing before the schematic loads", async () => {
    const { nodes, edges, key } = await createSchematic();
    // This client did not read the schematic.
    const Wrapper = await createAsyncSynnaxWrapper({ client: createTestClient() });
    const wrapper = scoped(Wrapper, key);
    const params = {
      selected: { current: [] },
      onSelect: vi.fn(),
      sizeOf: () => null,
      boxOf: () => null,
    };
    const { result } = renderHook(() => Copy.useClipboard(params), { wrapper });
    const payload = JSON.stringify({ version: 2, anchor: xy.ZERO, nodes, edges });
    const event = createClipboardEvent(createDataTransfer({ [MIME]: payload }));
    await act(async () => result.current.onPaste(event, xy.ZERO));
    expect(event.preventDefault).not.toHaveBeenCalled();
    expect(params.onSelect).not.toHaveBeenCalled();
  });

  describe("text styles", () => {
    const createStyle = async (project?: project.Key): Promise<text.Style> =>
      await client.textStyles.create({
        name: `style_${uuid.create()}`,
        size: 31,
        weight: 650,
        project,
      });

    const createStyled = async (
      { key }: Pick<text.Style, "key">,
      project?: project.Key,
    ): Promise<schematic.Schematic> => {
      const textStyle: text.Ref = { type: "named", key };
      const label = { textStyle };
      return await createSchematic(
        {
          nodes: [
            {
              key: "box",
              position: xy.ZERO,
              config: { variant: "text_box", textStyle, label },
            },
            {
              key: "tank",
              position: { x: 100, y: 0 },
              config: { variant: "tank", label },
            },
          ],
          edges: [
            {
              ...pipe("line", "box", "tank"),
              config: { variant: "pipe", label },
            },
          ],
        },
        project,
      );
    };

    const copyAll = async (schem: schematic.Schematic): Promise<string> => {
      const result = await renderClipboard(schem, {
        selected: ["box", "tank", "line"],
      });
      const data = createDataTransfer();
      act(() => result.current.clipboard.onCopy(createClipboardEvent(data), xy.ZERO));
      return data.getData(MIME);
    };

    // Returns the text style of the text box, of each label, and of the line's label.
    const pasteAll = async (
      schem: schematic.Schematic,
      raw: string,
    ): Promise<text.Ref[]> => {
      const result = await renderClipboard(schem, { selected: [] });
      const before = new Set(schem.nodes.map(({ key }) => key));
      const event = createClipboardEvent(createDataTransfer({ [MIME]: raw }));
      await act(async () => result.current.clipboard.onPaste(event, xy.ZERO));
      await waitFor(() =>
        expect(result.current.nodes).toHaveLength(schem.nodes.length + 2),
      );
      const saved = await createTestClient().schematics.retrieve(schem.key);
      const nodes = saved.nodes.filter(({ key }) => !before.has(key));
      const box = nodes.find(({ config }) => config.variant === "text_box")?.config;
      const tank = nodes.find(({ config }) => config.variant === "tank")?.config;
      const line = saved.edges.at(-1)?.config;
      assert(box?.variant === "text_box");
      assert(tank?.variant === "tank");
      assert(line?.variant === "pipe");
      return [
        box.textStyle,
        box.label.textStyle,
        tank.label.textStyle,
        line.label.textStyle,
      ];
    };

    const FIXED: text.Ref = { type: "fixed", size: 31, weight: 650 };
    const four = (ref: text.Ref): text.Ref[] => [ref, ref, ref, ref];

    it("keeps a style that the schematic can use", async () => {
      const style = await createStyle();
      const schem = await createStyled(style);
      expect(await pasteAll(schem, await copyAll(schem))).toEqual(
        four({ type: "named", key: style.key }),
      );
    });

    it("pastes the last size and weight of a deleted style", async () => {
      const style = await createStyle();
      const schem = await createStyled(style);
      const raw = await copyAll(schem);
      await client.textStyles.dispatch(
        style.key,
        text.set({ path: ["size"], value: 40 }),
      );
      await client.textStyles.delete(style.key);
      expect(await pasteAll(schem, raw)).toEqual(four({ ...FIXED, size: 40 }));
    });

    it("pastes the size and the weight of a style of another project", async () => {
      const { key } = await client.projects.create({ name: `from_${uuid.create()}` });
      const raw = await copyAll(await createStyled(await createStyle(key), key));
      expect(await pasteAll(await createSchematic(), raw)).toEqual(four(FIXED));
    });

    it("pastes the size and the weight of a style that the Core lacks", async () => {
      const style = await createStyle();
      const raw = await copyAll(await createStyled(style));
      // Another Core holds the same document and another set of styles.
      const elsewhere = raw.replaceAll(style.key, uuid.create());
      expect(await pasteAll(await createSchematic(), elsewhere)).toEqual(four(FIXED));
    });

    it("pastes the default for a style that nothing knows", async () => {
      const style = await createStyle();
      const payload = JSON.parse(await copyAll(await createStyled(style)));
      delete payload.inlines;
      const raw = JSON.stringify(payload).replaceAll(style.key, uuid.create());
      const box = schematic.textBoxNodeConfigZ.parse({ variant: "text_box" });
      const line = schematic.pipeEdgeConfigZ.parse({ variant: "pipe" });
      expect(await pasteAll(await createSchematic(), raw)).toEqual([
        box.textStyle,
        box.label.textStyle,
        box.label.textStyle,
        line.label.textStyle,
      ]);
    });
  });

  it.each([
    { name: "that is not there", raw: "" },
    { name: "that is not JSON", raw: "not json {" },
    {
      name: "from a Console that kept configs apart",
      raw: JSON.stringify({
        version: 1,
        nodes: [{ key: "old", position: { x: 0, y: 0 } }],
        edges: [],
        configs: { old: { variant: "readout" } },
        anchor: { x: 0, y: 0 },
      }),
    },
  ])("leaves a paste to the browser for a payload $name", async ({ raw }) => {
    const result = await renderClipboard(await createSchematic(), { selected: [] });
    const event = createClipboardEvent(createDataTransfer({ [MIME]: raw }));
    await act(async () => {
      result.current.clipboard.onPaste(event, xy.ZERO);
    });
    expect(result.current.nodes.map((n) => n.key)).toEqual(["n1", "n2", "n3"]);
    expect(event.preventDefault).not.toHaveBeenCalled();
  });

  // The menu sends a copy event for a cut, as browsers fire a cut only in text.
  describe("from a menu", () => {
    const renderMenu = async () => {
      const el = document.createElement("div");
      document.body.appendChild(el);
      onTestFinished(() => el.remove());
      const result = await renderClipboard(await createSchematic(), {
        selected: ["n1"],
        container: { current: el },
      });
      const copy = () =>
        result.current.clipboard.onCopy(
          createClipboardEvent(createDataTransfer()),
          xy.ZERO,
        );
      Object.defineProperty(document, "execCommand", {
        configurable: true,
        value: () => {
          copy();
          return true;
        },
      });
      onTestFinished(() => void Reflect.deleteProperty(document, "execCommand"));
      return result;
    };

    it("removes what a cut writes, and nothing on a copy", async () => {
      const result = await renderMenu();
      act(() => result.current.clipboard.copy());
      expect(result.current.nodes).toHaveLength(3);
      act(() => result.current.clipboard.cut());
      await waitFor(() => expect(result.current.nodes).toHaveLength(2));
    });

    it("pastes in one schematic what another copied", async () => {
      const Wrapper = await createAsyncSynnaxWrapper({ client });
      const [from, to] = [await createSchematic(), await createSchematic()];
      const container = { current: document.createElement("div") };
      const clipboards = new Map<string, Copy.UseClipboardReturn>();
      const Probe = ({ of }: { of: string }): null => {
        const selected = { current: ["n1"] };
        const params = {
          selected,
          onSelect: vi.fn(),
          sizeOf: () => null,
          boxOf: () => null,
          container,
        };
        clipboards.set(of, Copy.useClipboard(params));
        return null;
      };
      for (const { key } of [from, to]) await loadSchematic(Wrapper, key);
      render(
        <Wrapper>
          <clipboard.Provider>
            {[from.key, to.key].map((key) => (
              <Schematic.Scope.Provider key={key} value={key}>
                <Probe of={key} />
              </Schematic.Scope.Provider>
            ))}
          </clipboard.Provider>
        </Wrapper>,
      );
      container.current.addEventListener("paste", (e) =>
        clipboards
          .get(to.key)
          ?.onPaste(e as unknown as ClipboardEvent<HTMLDivElement>, xy.ZERO),
      );
      clipboards
        .get(from.key)
        ?.onCopy(createClipboardEvent(createDataTransfer()), xy.ZERO);
      stubPasteRefused();
      await act(async () => clipboards.get(to.key)?.paste());
      await expect
        .poll(async () => (await client.schematics.retrieve({ key: to.key })).nodes)
        .toHaveLength(4);
    });
  });
});

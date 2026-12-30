// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type schematic } from "@synnaxlabs/client";
import { CSS as LyraCSS } from "@synnaxlabs/lyra/css";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, sleep, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Schematic } from "@/schematic";
import {
  body,
  boxSelect,
  center,
  client,
  copyAndPaste,
  drag,
  ends,
  focusCanvas,
  near,
  type NewNode,
  nodesOf,
  pausedDrag,
  pipe,
  pixels,
  pressDuplicate,
  query,
  type Rendered,
  renderSchematic,
  step,
  tap,
  toFlow,
  valve,
} from "@/schematic/editing/testutil";
import { Diagram } from "@/vis/diagram";

// The copy lands right of the selection by its width and 24 px, on the grid.
const besideOf = (width: number): number =>
  Math.ceil((width + 24) / Diagram.snap.GRID) * Diagram.snap.GRID;

// The screen is the diagram at zoom 1, so a box on the screen has the size it has in
// the diagram.
const boxOf = (key: string): box.Box => {
  const r = query(`.react-flow__node[data-id="${key}"]`).getBoundingClientRect();
  return box.construct(
    toFlow({ x: r.left, y: r.top }),
    toFlow({ x: r.right, y: r.bottom }),
  );
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("place", () => {
    const BOX: Diagram.snap.State = { disabled: false, mode: "box" };
    // The view fits these when it mounts, so a landing does not move the view.
    const FAR = [valve("y", { x: 0, y: 0 }), valve("z", { x: 600, y: 402 })];

    const onGrid = ({ x, y }: xy.XY): boolean =>
      [x, y].every((v) => {
        const cells = v / Diagram.snap.GRID;
        return Math.abs(cells - Math.round(cells)) < 1e-3;
      });

    const landed = (s: Rendered): string[] =>
      s.onSelectionChange.mock.calls.flatMap(([keys, options]) =>
        options?.placed === true ? keys : [],
      );

    const add = async (s: Rendered): Promise<schematic.Node> => {
      const count = landed(s).length;
      await s.add();
      await waitFor(() => expect(landed(s)).toHaveLength(count + 1));
      const key = landed(s)[count];
      const node = (await s.stored()).nodes.find((n) => n.key === key);
      if (node == null) throw new Error(`symbol ${key} did not land`);
      return node;
    };

    it("should land a symbol added with no position at the view center, on the grid, and select it", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const node = await add(s);
      expect(onGrid(node.position)).toBe(true);
      const middle = toFlow(center(query(".react-flow")));
      expect(xy.distance(box.center(boxOf(node.key)), middle)).toBeLessThan(
        Diagram.snap.GRID,
      );
      expect(s.onSelectionChange).toHaveBeenLastCalledWith([node.key], {
        placed: true,
      });
    });

    it("should choose the container at each assembly's final center", async () => {
      const container: NewNode = {
        key: "c",
        position: { x: 210, y: 92 },
        config: {
          variant: "group_box",
          wall: {
            kind: "sealed",
            outline: { type: "builtin", name: "outline_can" },
            dimensions: { width: 220, height: 260 },
          },
        },
      };
      const s = await renderSchematic([...FAR, container], [], [], {
        snap: BOX,
        listed: "heat_exchanger_coil",
      });
      const addAssembly = async () => {
        const count = landed(s).length;
        await s.add();
        await waitFor(() => expect(landed(s)).toHaveLength(count + 3));
        const keys = landed(s).slice(count);
        const { nodes } = await s.stored();
        return nodes.find(
          (n) => keys.includes(n.key) && n.config.variant === "group_box",
        )!;
      };
      const first = await addAssembly();
      expect(first.parent).toBe("c");
      const second = await addAssembly();
      expect(box.center(boxOf(second.key)).x).toBeGreaterThan(430);
      expect(second.parent).toBeUndefined();
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(6));
      s.redo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(9);
        expect(nodes.find((n) => n.key === second.key)?.parent).toBeUndefined();
      });
    });

    it("should land the next symbol right of the last by its width and 24 px", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const first = await add(s);
      const second = await add(s);
      const gap = box.left(boxOf(second.key)) - box.right(boxOf(first.key));
      expect(Math.abs(gap - 24)).toBeLessThanOrEqual(Diagram.snap.GRID / 2);
      expect(box.center(boxOf(second.key)).y).toBeCloseTo(
        box.center(boxOf(first.key)).y,
        0,
      );
    });

    it("should land at the view center again once the last symbol moves", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const first = await add(s);
      const from = body(first.key);
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const moved = (await s.stored()).nodes.find((n) => n.key === first.key);
        expect(moved?.position).not.toEqual(first.position);
      });
      const second = await add(s);
      expect(second.position).toEqual(first.position);
    });

    it("should start a row under the first when the next spot leaves the view", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const r = query(".react-flow").getBoundingClientRect();
      const view = box.construct(
        toFlow({ x: r.left, y: r.top }),
        toFlow({ x: r.right, y: r.bottom }),
      );
      const first = await add(s);
      const row = [first.key];
      let node = await add(s);
      for (let i = 0; node.position.x > first.position.x; i++) {
        expect(i).toBeLessThan(20);
        expect(box.contains(view, boxOf(node.key))).toBe(true);
        row.push(node.key);
        node = await add(s);
      }
      expect(row.length).toBeGreaterThan(1);
      expect(node.position.x).toEqual(first.position.x);
      const bottom = Math.max(...row.map((k) => box.bottom(boxOf(k))));
      const gap = box.top(boxOf(node.key)) - bottom;
      expect(Math.abs(gap - 24)).toBeLessThanOrEqual(Diagram.snap.GRID / 2);
      expect(box.contains(view, boxOf(node.key))).toBe(true);
    });

    it("should take back a landed symbol in one undo step", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      await add(s);
      s.undo();
      await nodesOf(s, FAR.length);
    });

    it("should give the canvas the focus, so Control+D copies the landed symbol", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      screen.getByText("Add part").focus();
      const node = await add(s);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
      await pressDuplicate();
      await nodesOf(s, FAR.length + 2);
    });
  });

  describe("duplicate", () => {
    it("should copy the selection to its right on Control+D and select the copy", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      const { width } = box.dims(boxOf("a"));
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 2);
      const copy = nodes.find((n) => n.key !== "a")!;
      expect(copy.position).toEqual({ x: 102 + besideOf(width), y: 102 });
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
    });

    it("should select one symbol after an undo takes the copy away", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      focusCanvas();
      await pressDuplicate();
      const copy = (await nodesOf(s, 2)).find((n) => n.key !== "a")!;
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
      s.undo();
      await nodesOf(s, 1);
      await tap(body("a"));
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual(["a"]),
      );
      expect(document.querySelector(`.${CSS.BM("schematic", "multi")}`)).toBeNull();
    });

    it("should repeat the person's move of the copy on a second Control+D", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      focusCanvas();
      await pressDuplicate();
      const copy = (await nodesOf(s, 2)).find((n) => n.key !== "a")!;
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
      const from = body(copy.key);
      await drag(from, xy.translate(from, { x: -30, y: 90 }));
      let moved = copy.position;
      await waitFor(async () => {
        moved = (await s.stored()).nodes.find((n) => n.key === copy.key)!.position;
        expect(moved).not.toEqual(copy.position);
      });
      focusCanvas();
      await pressDuplicate();
      const third = (await nodesOf(s, 3)).find(
        (n) => ![copy.key, "a"].includes(n.key),
      )!;
      expect(third.position).toEqual(
        xy.translate(moved, xy.sub(moved, { x: 102, y: 102 })),
      );
    });

    it("should copy each pipe between two copied symbols", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 102, y: 102 }), valve("b", { x: 402, y: 102 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        ["a", "b"],
      );
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 4);
      const copies = nodes.filter((n) => !["a", "b"].includes(n.key));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(edges).toHaveLength(2);
        const copied = edges.find((e) => e.key !== "e")!;
        expect(copies.map((n) => n.key)).toContain(copied.source.node);
        expect(copies.map((n) => n.key)).toContain(copied.target.node);
      });
    });

    it("should duplicate from the menu of a symbol", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Duplicate/, hidden: true }),
      );
      await nodesOf(s, 2);
    });
  });

  describe("Option-drag", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })];
    const PIPE = pipe("e", ["a", "2"], ["b", "1"]);
    const ALT = { altKey: true };

    it("should leave a copy wired to the pipes out of the drag", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes).toHaveLength(3);
        const copy = nodes.find((n) => !["a", "b"].includes(n.key))!;
        expect(copy.position).toEqual({ x: 400, y: 100 });
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
        expect(ends(edges)).toEqual([`a:2>${copy.key}:1`]);
      });
    });

    it("should take back the copy and the move in one undo step", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 400, y: 100 }],
        ]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should take back the copy and a move with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 400, y: 100 }],
        ]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should keep a drag just before an Option-drag out of its undo step", async () => {
      // With no pipes, both drags move the same symbol and nothing else.
      const s = await renderSchematic(NODES, [], ["b"]);
      const from = body("b");
      const by = { x: 0, y: 60 };
      await drag(from, xy.translate(from, by));
      // React Flow starts moving the valve after its drag threshold, so the pointer
      // can stop on a resize grip. Grab the valve again at its new center.
      const moved = body("b");
      const placed = toFlow(moved);
      await drag(moved, xy.translate(moved, by), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(2);
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
        expect(near(toFlow(body("b")), placed)).toBe(true);
      });
    });

    it("should repeat the move on the next Control+D", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      let moved = NODES[1].position;
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(3);
        moved = nodes.find((n) => n.key === "b")!.position;
        expect(moved.y).toBeGreaterThan(100);
      });
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 4);
      const known = new Set(["a", "b", ...nodes.slice(0, 3).map((n) => n.key)]);
      const last = nodes.find((n) => !known.has(n.key)) ?? nodes[3];
      expect(last.position).toEqual(
        xy.translate(moved, xy.sub(moved, NODES[1].position)),
      );
    });

    it("should leave no copy when the drag moves nothing", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const drawn = (): number => document.querySelectorAll(".react-flow__node").length;
      const from = body("b");
      // Just past the drag threshold, so the drag starts and the valve stays in place.
      const held = xy.translate(from, { x: 0, y: 6 });
      await step("pointerdown", from, 1, ALT);
      await step("pointermove", held, 1, ALT);
      await waitFor(() => expect(drawn()).toBe(3));
      await step("pointerup", held, 0, ALT);
      await waitFor(() => expect(drawn()).toBe(2));
      const { nodes, edges } = await s.stored();
      expect(nodes).toHaveLength(2);
      expect(ends(edges)).toEqual(["a:2>b:1"]);
    });

    it("should move a symbol without a copy when Option is not held", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
      });
      expect((await s.stored()).nodes).toHaveLength(2);
    });
  });

  describe("channel drop", () => {
    const FAR = [valve("y", { x: 0, y: 0 }), valve("z", { x: 600, y: 402 })];
    const KEYS = new Set(FAR.map((n) => n.key));

    const createChannels = async (
      ...specs: Array<[suffix: string, dataType: DataType]>
    ): Promise<channel.Channel[]> => {
      const base = `drop_${uuid.create().slice(0, 8)}`;
      return await client.channels.create(
        specs.map(([suffix, dataType]) => ({
          name: `${base}${suffix}`,
          dataType,
          virtual: true,
        })),
      );
    };

    // made returns the nodes the drop made, from the top of the column down.
    const made = async (s: Rendered, count: number): Promise<schematic.Node[]> => {
      let nodes: schematic.Node[] = [];
      await waitFor(async () => {
        nodes = (await s.stored()).nodes.filter((n) => !KEYS.has(n.key));
        expect(nodes).toHaveLength(count);
      });
      return nodes.sort((a, b) => a.position.y - b.position.y);
    };

    const pane = (): xy.XY => center(query(".react-flow"));

    it("should make a readout at the pointer for a numeric channel, and select it", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const s = await renderSchematic(FAR);
      const at = toFlow(pane());
      await s.drop([ch.key], pane());
      const [node] = await made(s, 1);
      expect(xy.distance(node.position, at)).toBeLessThan(1);
      expect(node).toMatchObject({
        name: ch.name,
        config: { variant: "readout", channel: ch.key },
      });
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
    });

    it("should make one valve for a uint8 command and state pair", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const s = await renderSchematic(FAR);
      await s.drop([cmd.key, state.key], pane());
      const [node] = await made(s, 1);
      expect(node.name).toBe(state.name.replace(/_state$/, ""));
      expect(node.config).toMatchObject({
        variant: "symbol",
        spec: { type: "builtin", name: "gate_valve" },
        states: [
          {
            key: "active",
            source: { type: "channel", key: state.key, command: cmd.key },
          },
        ],
      });
    });

    it("should stack several channels in one column, in their order", async () => {
      const channels = await createChannels(
        ["_a", DataType.FLOAT32],
        ["_b", DataType.STRING],
        ["_c", DataType.FLOAT32],
      );
      const s = await renderSchematic(FAR);
      await s.drop(
        channels.map((c) => c.key),
        pane(),
      );
      const nodes = await made(s, 3);
      expect(nodes.map((n) => n.config)).toMatchObject(
        channels.map((c) => ({ variant: "readout", channel: c.key })),
      );
      expect(new Set(nodes.map((n) => n.position.x)).size).toBe(1);
      await waitFor(() => {
        const boxes = nodes.map((n) => boxOf(n.key));
        for (let i = 1; i < boxes.length; i++)
          expect(box.top(boxes[i])).toBeGreaterThan(box.bottom(boxes[i - 1]));
      });
    });

    it("should take back a drop of several channels in one undo step", async () => {
      const channels = await createChannels(
        ["_a", DataType.FLOAT32],
        ["_b", DataType.FLOAT32],
      );
      const s = await renderSchematic(FAR);
      await s.drop(
        channels.map((c) => c.key),
        pane(),
      );
      await made(s, 2);
      s.undo();
      await made(s, 0);
    });

    it("should bind a symbol that the channels drop on, and select it", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const s = await renderSchematic(FAR);
      await s.drop([state.key, cmd.key], body("y"));
      await waitFor(async () => {
        const node = (await s.stored()).nodes.find((n) => n.key === "y");
        expect(node?.config).toMatchObject({
          states: [
            {
              key: "active",
              source: { type: "channel", key: state.key, command: cmd.key },
            },
          ],
        });
      });
      expect((await s.stored()).nodes).toHaveLength(FAR.length);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual(["y"]),
      );
    });

    it.each([
      { how: "duplicate", copy: pressDuplicate },
      { how: "paste", copy: copyAndPaste },
    ])("should keep the channels of a bound valve on a $how", async ({ copy }) => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const states = [
        {
          key: "active",
          source: { type: "channel" as const, key: state.key, command: cmd.key },
        },
      ];
      const bound: NewNode = {
        key: "a",
        position: { x: 102, y: 102 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          orientation: "left",
          states,
        },
      };
      const s = await renderSchematic([bound], [], ["a"]);
      focusCanvas();
      await copy();
      const copied = (await nodesOf(s, 2)).find((n) => n.key !== "a");
      expect(copied?.config).toMatchObject({ states });
    });

    it("should bind a symbol in the selection box that the channels drop on", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const nodes = [valve("y", { x: 100, y: 100 }), valve("z", { x: 300, y: 100 })];
      const s = await renderSchematic(nodes);
      await boxSelect("y", "z");
      await s.drop([state.key, cmd.key], body("z"));
      await waitFor(async () => {
        const node = (await s.stored()).nodes.find((n) => n.key === "z");
        expect(node?.config).toMatchObject({
          states: [
            {
              key: "active",
              source: { type: "channel", key: state.key, command: cmd.key },
            },
          ],
        });
      });
      expect((await s.stored()).nodes).toHaveLength(nodes.length);
    });

    it("should make a symbol when the channel does not fit the symbol under it", async () => {
      const [ch] = await createChannels(["", DataType.STRING]);
      const s = await renderSchematic(FAR);
      await s.drop([ch.key], body("y"));
      const [node] = await made(s, 1);
      expect(node.config).toMatchObject({ variant: "readout", channel: ch.key });
      const y = (await s.stored()).nodes.find((n) => n.key === "y");
      expect(y?.config).toMatchObject({ states: [] });
    });

    it.each([DataType.FLOAT32, DataType.STRING])(
      "should give a readout a %s channel that drops on it, and keep the rest",
      async (dataType) => {
        const [first, next] = await createChannels(
          ["_a", DataType.UINT8],
          ["_b", dataType],
        );
        const s = await renderSchematic([
          {
            key: "r",
            position: { x: 200, y: 200 },
            config: { variant: "readout", channel: first.key, units: "psi" },
          },
        ]);
        await s.drop([next.key], body("r"));
        await waitFor(async () =>
          expect((await s.stored()).nodes[0].config).toMatchObject({
            variant: "readout",
            channel: next.key,
            units: "psi",
          }),
        );
        expect((await s.stored()).nodes).toHaveLength(1);
      },
    );

    it("should put a symbol that channels make inside a container in it", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const container: NewNode = {
        key: "c",
        position: { x: 150, y: 100 },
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
      const s = await renderSchematic([...FAR, container]);
      await s.drop([ch.key], center(query('.react-flow__node[data-id="c"]')));
      await waitFor(async () => {
        const nodes = (await s.stored()).nodes.filter(
          (n) => !KEYS.has(n.key) && n.key !== "c",
        );
        expect(nodes).toHaveLength(1);
        expect(nodes[0]).toMatchObject({ config: { variant: "readout" }, parent: "c" });
      });
    });

    describe("in view mode", () => {
      // A refused drop sends nothing, so the specs wait for a send that never comes.
      const settle = async (): Promise<void> =>
        await act(async () => await sleep.sleep(TimeSpan.milliseconds(500)));

      it("should add no symbol for channels dropped on the canvas", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drop([ch.key], pane());
        await settle();
        expect(document.querySelectorAll(".react-flow__node")).toHaveLength(FAR.length);
        expect((await s.stored()).nodes).toHaveLength(FAR.length);
      });

      it("should bind no channel to a symbol that the channels drop on", async () => {
        const [cmd, state] = await createChannels(
          ["_cmd", DataType.UINT8],
          ["_state", DataType.UINT8],
        );
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drop([state.key, cmd.key], body("y"));
        await settle();
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "y")?.config).toMatchObject({ states: [] });
      });

      it("should add no symbol dropped from the symbol list", async () => {
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.haul(
          [
            Schematic.createHaulItem({
              key: uuid.create(),
              config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
            }),
          ],
          pane(),
        );
        await settle();
        expect(document.querySelectorAll(".react-flow__node")).toHaveLength(FAR.length);
        expect((await s.stored()).nodes).toHaveLength(FAR.length);
      });
    });

    describe("highlight", () => {
      const canvas = (): Element => query(".react-flow");

      it("should mark the canvas as a drop target while channels drag in edit mode", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR);
        expect(canvas()).not.toHaveAttribute("data-droppable");
        await s.drag([ch.key]);
        expect(canvas()).toHaveAttribute("data-droppable");
        fireEvent.dragEnter(canvas());
        expect(canvas()).toHaveAttribute("data-drag-over");
      });

      it("should not mark the canvas while a symbol drags over it", async () => {
        const s = await renderSchematic(FAR);
        await s.lift([
          Schematic.createHaulItem({
            key: uuid.create(),
            config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
          }),
        ]);
        fireEvent.dragEnter(canvas());
        expect(canvas()).not.toHaveAttribute("data-droppable");
        expect(canvas()).not.toHaveAttribute("data-drag-over");
      });

      it("should not mark the canvas while channels drag in view mode", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drag([ch.key]);
        expect(canvas()).not.toHaveAttribute("data-droppable");
      });

      it("should paint the highlight where the canvas is empty", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        // The highlight tokens resolve on the document root, so the theme goes there.
        const root = document.documentElement;
        onTestFinished(() => LyraCSS.removeVars(root, "--pluto"));
        LyraCSS.applyVars(
          root,
          Theming.toCSSVars(Theming.themeZ.parse(Theming.SYNNAX_LIGHT)),
        );
        const s = await renderSchematic(FAR);
        const at = pane();
        const points = Array.from({ length: 25 }, (_, i) =>
          xy.translate(at, { x: (i % 5) * 3, y: Math.floor(i / 5) * 3 }),
        );
        const before = await pixels(points);
        await s.drag([ch.key]);
        fireEvent.dragEnter(canvas());
        const after = await pixels(points);
        // A dot of the grid draws over the highlight, so only most points change.
        const changed = after.filter(
          (c, i) => Math.hypot(...c.map((v, j) => v - before[i][j])) > 8,
        );
        expect(changed.length).toBeGreaterThan(points.length / 2);
      });
    });

    it("should give the canvas the focus, so Control+D copies what the drop made", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const s = await renderSchematic(FAR);
      screen.getByText("Add part").focus();
      await s.drop([ch.key], pane());
      const [node] = await made(s, 1);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
      await pressDuplicate();
      await made(s, 2);
    });
  });
});

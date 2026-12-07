// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type record, xy } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import type { RefObject } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Diagram } from "@/vis/diagram";

type ClipboardEvent = Parameters<Diagram.ClipboardHandler>[0];

const MIME = "application/test-diagram";

interface Node extends Diagram.ClipboardNode {
  type: string;
}

interface Edge extends Diagram.ClipboardEdge {
  key: string;
}

const node = (key: string, position: xy.XY, type = "value"): Node => ({
  key,
  position,
  type,
});

const edge = (key: string, source: string, target: string): Edge => ({
  key,
  source: { node: source },
  target: { node: target },
});

const edgeKey = (e: Edge): string => e.key;

/**
 * fakeClipboardEvent builds a minimal ReactClipboardEvent backed by an in-memory
 * data store, recording whether preventDefault was called.
 */
const fakeClipboardEvent = (initial: Record<string, string> = {}) => {
  const store = new Map<string, string>(Object.entries(initial));
  const preventDefault = vi.fn();
  const event = {
    preventDefault,
    clipboardData: {
      getData: (mime: string) => store.get(mime) ?? "",
      setData: (mime: string, data: string) => {
        store.set(mime, data);
      },
    },
  } as unknown as ClipboardEvent;
  return { event, store, preventDefault };
};

const makeAdapter = (
  snapshot: Diagram.Snapshot<Node, Edge> | null,
): Diagram.ClipboardAdapter<Node, Edge> => ({
  mime: MIME,
  edgeKey,
  getSnapshot: () => snapshot,
  apply: vi.fn(),
  remove: vi.fn(),
});

const pasteResultOf = (
  adapter: Diagram.ClipboardAdapter<Node, Edge>,
): Diagram.PasteResult<Node, Edge> => vi.mocked(adapter.apply).mock.calls[0][0];

interface RenderClipboardOpts {
  onCut?: (remaining: string[]) => void;
  container?: RefObject<HTMLDivElement | null>;
}

const renderClipboard = (
  adapter: Diagram.ClipboardAdapter<Node, Edge>,
  selected?: string[],
  opts: RenderClipboardOpts = {},
) =>
  renderHook(() => Diagram.useClipboard({ adapter, selected, ...opts })).result.current;

const readPayload = (store: Map<string, string>) => JSON.parse(store.get(MIME) ?? "");

describe("clipboard", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe("onCopy", () => {
    it("should write the selected nodes and edges to the clipboard", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.construct(0, 0)), node("b", xy.construct(10, 20))],
        edges: [edge("e1", "a", "b")],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a", "b", "e1"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(preventDefault).toHaveBeenCalled();
      const payload = readPayload(store);
      expect(payload.version).toEqual(2);
      expect(payload.nodes.map((n: Node) => n.key)).toEqual(["a", "b"]);
      expect(payload.edges.map((e: Edge) => e.key)).toEqual(["e1"]);
    });

    it("should write a human-readable description to text/plain", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [edge("e1", "a", "b")],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a", "b", "e1"]);
      const { event, store } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(store.get("text/plain")).toEqual("2 nodes, 1 edge");
    });

    it("should singularize a single node and pluralize zero edges", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a"]);
      const { event, store } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(store.get("text/plain")).toEqual("1 node, 0 edges");
    });

    it("should only copy items that are selected", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO), node("c", xy.ZERO)],
        edges: [edge("e1", "a", "b"), edge("e2", "b", "c")],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a", "b", "e1"]);
      const { event, store } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      const payload = readPayload(store);
      expect(payload.nodes.map((n: Node) => n.key)).toEqual(["a", "b"]);
      expect(payload.edges.map((e: Edge) => e.key)).toEqual(["e1"]);
    });

    it("should include configs for the copied nodes and edges only", () => {
      const configs: Record<string, record.Unknown> = {
        a: { label: "A" },
        b: { label: "B" },
        e1: { stroke: "red" },
      };
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [edge("e1", "a", "b")],
        configs,
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a", "e1"]);
      const { event, store } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      const payload = readPayload(store);
      expect(payload.configs).toEqual({ a: { label: "A" }, e1: { stroke: "red" } });
    });

    it("should compute the anchor as the centroid of the copied nodes", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.construct(0, 0)), node("b", xy.construct(10, 30))],
        edges: [],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a", "b"]);
      const { event, store } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      const payload = readPayload(store);
      expect(payload.anchor).toEqual({ x: 5, y: 15 });
    });

    it("should defer to the browser when a text selection exists", () => {
      vi.spyOn(window, "getSelection").mockReturnValue({
        toString: () => "selected text",
      } as Selection);
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["a"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
    });

    it("should do nothing when the snapshot is unavailable", () => {
      const { onCopy } = renderClipboard(makeAdapter(null), ["a"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
    });

    it("should do nothing when nothing is selected", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot));
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
    });

    it("should do nothing when the selection matches no nodes or edges", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [edge("e1", "a", "a")],
        configs: {},
      };
      const { onCopy } = renderClipboard(makeAdapter(snapshot), ["missing"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
    });
  });

  describe("onCut", () => {
    it("should write the selection and remove it from the diagram", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [edge("e1", "a", "b")],
        configs: {},
      };
      const adapter = makeAdapter(snapshot);
      const { onCut } = renderClipboard(adapter, ["a", "b", "e1"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCut(event, xy.ZERO);
      expect(preventDefault).toHaveBeenCalled();
      const payload = readPayload(store);
      expect(payload.nodes.map((n: Node) => n.key)).toEqual(["a", "b"]);
      expect(payload.edges.map((e: Edge) => e.key)).toEqual(["e1"]);
      expect(adapter.remove).toHaveBeenCalledWith({
        nodes: ["a", "b"],
        edges: ["e1"],
      });
    });

    it("should report the surviving selection to onCut", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const onCutCb = vi.fn();
      // "b" is selected but absent from the snapshot, so it survives the cut.
      const snapshotOnlyA = { ...snapshot, nodes: [node("a", xy.ZERO)] };
      const { onCut } = renderClipboard(makeAdapter(snapshotOnlyA), ["a", "b"], {
        onCut: onCutCb,
      });
      const { event } = fakeClipboardEvent();
      onCut(event, xy.ZERO);
      expect(onCutCb).toHaveBeenCalledWith(["b"]);
    });

    it("should not invoke onCut when nothing was written", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const onCutCb = vi.fn();
      const { onCut } = renderClipboard(makeAdapter(snapshot), [], { onCut: onCutCb });
      const { event } = fakeClipboardEvent();
      onCut(event, xy.ZERO);
      expect(onCutCb).not.toHaveBeenCalled();
    });

    it("should not remove anything when nothing is selected", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const adapter = makeAdapter(snapshot);
      const { onCut } = renderClipboard(adapter);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCut(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
      expect(adapter.remove).not.toHaveBeenCalled();
    });

    it("should defer to the browser when a text selection exists", () => {
      vi.spyOn(window, "getSelection").mockReturnValue({
        toString: () => "selected text",
      } as Selection);
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
      };
      const adapter = makeAdapter(snapshot);
      const { onCut } = renderClipboard(adapter, ["a"]);
      const { event, store, preventDefault } = fakeClipboardEvent();
      onCut(event, xy.ZERO);
      expect(preventDefault).not.toHaveBeenCalled();
      expect(store.has(MIME)).toBe(false);
      expect(adapter.remove).not.toHaveBeenCalled();
    });
  });

  describe("onPaste", () => {
    const writePayload = (
      store: Map<string, string>,
      payload: Record<string, unknown>,
    ) => store.set(MIME, JSON.stringify(payload));

    it("should remap node keys and offset positions to the cursor", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [node("a", xy.construct(0, 0)), node("b", xy.construct(10, 10))],
        edges: [],
        configs: {},
        anchor: { x: 5, y: 5 },
      });
      onPaste(event, xy.construct(105, 205));
      expect(adapter.apply).toHaveBeenCalledOnce();
      const result = pasteResultOf(adapter);
      expect(result.nodes).toHaveLength(2);
      result.nodes.forEach((pasted) => {
        expect(pasted.node.key).not.toEqual("a");
        expect(pasted.node.key).not.toEqual("b");
      });
      // offset = cursor - anchor = (100, 200)
      expect(result.nodes[0].node.position).toEqual({ x: 100, y: 200 });
      expect(result.nodes[1].node.position).toEqual({ x: 110, y: 210 });
      expect(Object.values(result.remap)).toEqual(result.nodes.map((n) => n.node.key));
    });

    it("should preserve other node fields while replacing the key", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [node("a", xy.ZERO, "valve")],
        edges: [],
        configs: {},
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      const result = pasteResultOf(adapter);
      expect(result.nodes[0].node.type).toEqual("valve");
    });

    it("should remap edge endpoints onto the freshly generated node keys", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [edge("e1", "a", "b")],
        configs: {},
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      const result = pasteResultOf(adapter);
      const [keyA, keyB] = result.nodes.map((n) => n.node.key);
      expect(result.edges).toHaveLength(1);
      expect(result.edges[0].edge.source.node).toEqual(keyA);
      expect(result.edges[0].edge.target.node).toEqual(keyB);
    });

    it("should drop edges whose endpoints did not survive the paste", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [node("a", xy.ZERO)],
        edges: [edge("e1", "a", "ghost")],
        configs: {},
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      const result = pasteResultOf(adapter);
      expect(result.nodes).toHaveLength(1);
      expect(result.edges).toHaveLength(0);
    });

    it("should attach copied configs to pasted nodes and edges", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [node("a", xy.ZERO), node("b", xy.ZERO)],
        edges: [edge("e1", "a", "b")],
        configs: { a: { label: "A" }, e1: { stroke: "red" } },
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      const result = pasteResultOf(adapter);
      expect(result.nodes[0].config).toEqual({ label: "A" });
      expect(result.nodes[1].config).toBeUndefined();
      expect(result.edges[0].config).toEqual({ stroke: "red" });
    });

    it("should do nothing when there is no payload for the MIME type", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, preventDefault } = fakeClipboardEvent();
      onPaste(event, xy.ZERO);
      expect(adapter.apply).not.toHaveBeenCalled();
      expect(preventDefault).not.toHaveBeenCalled();
    });

    it("should do nothing when the payload is not valid JSON", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, preventDefault } = fakeClipboardEvent({ [MIME]: "not json {" });
      onPaste(event, xy.ZERO);
      expect(adapter.apply).not.toHaveBeenCalled();
      expect(preventDefault).not.toHaveBeenCalled();
    });

    it("should ignore payloads with a mismatched version", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store, preventDefault } = fakeClipboardEvent();
      writePayload(store, {
        version: 999,
        nodes: [node("a", xy.ZERO)],
        edges: [],
        configs: {},
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      expect(adapter.apply).not.toHaveBeenCalled();
      expect(preventDefault).not.toHaveBeenCalled();
    });

    it("should not apply when nothing survives the paste", () => {
      const adapter = makeAdapter(null);
      const { onPaste } = renderClipboard(adapter);
      const { event, store, preventDefault } = fakeClipboardEvent();
      writePayload(store, {
        version: 2,
        nodes: [],
        edges: [edge("e1", "a", "b")],
        configs: {},
        anchor: xy.ZERO,
      });
      onPaste(event, xy.ZERO);
      expect(adapter.apply).not.toHaveBeenCalled();
      expect(preventDefault).toHaveBeenCalled();
    });
  });

  describe("round trip", () => {
    it("should copy a selection and paste it back as fresh nodes and edges", () => {
      const snapshot: Diagram.Snapshot<Node, Edge> = {
        nodes: [node("a", xy.construct(0, 0)), node("b", xy.construct(20, 0))],
        edges: [edge("e1", "a", "b")],
        configs: { a: { label: "A" }, e1: { stroke: "red" } },
      };
      const adapter = makeAdapter(snapshot);
      const { onCopy, onPaste } = renderClipboard(adapter, ["a", "b", "e1"]);
      const { event } = fakeClipboardEvent();
      onCopy(event, xy.ZERO);
      onPaste(event, xy.construct(100, 100));
      const result = pasteResultOf(adapter);
      expect(result.nodes).toHaveLength(2);
      expect(result.edges).toHaveLength(1);
      const originalKeys = new Set(["a", "b"]);
      const UUID_REGEX =
        /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
      result.nodes.forEach((n) => {
        expect(originalKeys.has(n.node.key)).toBe(false);
        expect(n.node.key).toMatch(UUID_REGEX);
      });
      const [keyA, keyB] = result.nodes.map((n) => n.node.key);
      expect(result.edges[0].edge.source.node).toEqual(keyA);
      expect(result.edges[0].edge.target.node).toEqual(keyB);
      // anchor is centroid (10, 0); offset to cursor (100, 100) -> (90, 100).
      expect(result.nodes[0].node.position).toEqual({ x: 90, y: 100 });
      expect(result.nodes[1].node.position).toEqual({ x: 110, y: 100 });
    });
  });

  describe("duplicate", () => {
    const SNAPSHOT: Diagram.Snapshot<Node, Edge> = {
      nodes: [
        node("a", xy.construct(0, 0)),
        node("b", xy.construct(10, 20)),
        node("c", xy.construct(50, 50)),
      ],
      edges: [edge("e1", "a", "b"), edge("e2", "b", "c")],
      configs: { a: { label: "A" }, e1: { stroke: "red" }, e2: { stroke: "blue" } },
    };

    it("should copy the selected nodes moved by the offset", () => {
      const adapter = makeAdapter(SNAPSHOT);
      const { duplicate } = renderClipboard(adapter, ["a", "b"]);
      const remap = duplicate(xy.construct(30, 0));
      const result = pasteResultOf(adapter);
      expect(result.offset).toEqual({ x: 30, y: 0 });
      expect(result.nodes.map(({ node }) => node.position)).toEqual([
        { x: 30, y: 0 },
        { x: 40, y: 20 },
      ]);
      expect(remap).toEqual(result.remap);
      expect(result.nodes.map(({ node }) => node.key)).toEqual([remap?.a, remap?.b]);
      expect(remap?.a).not.toEqual("a");
    });

    it("should copy each edge between two copied nodes, selected or not", () => {
      const adapter = makeAdapter(SNAPSHOT);
      const { duplicate } = renderClipboard(adapter, ["a", "b"]);
      const remap = duplicate(xy.construct(30, 0));
      const { edges } = pasteResultOf(adapter);
      expect(edges).toHaveLength(1);
      expect(edges[0].edge.source.node).toEqual(remap?.a);
      expect(edges[0].edge.target.node).toEqual(remap?.b);
      expect(edges[0].config).toEqual({ stroke: "red" });
    });

    it("should attach the configs of the copied nodes", () => {
      const adapter = makeAdapter(SNAPSHOT);
      const { duplicate } = renderClipboard(adapter, ["a"]);
      duplicate(xy.construct(30, 0));
      expect(pasteResultOf(adapter).nodes[0].config).toEqual({ label: "A" });
    });

    it("should leave the clipboard as it is", () => {
      const adapter = makeAdapter(SNAPSHOT);
      const { duplicate, onPaste } = renderClipboard(adapter, ["a"]);
      duplicate(xy.construct(30, 0));
      const { event } = fakeClipboardEvent();
      onPaste(event, xy.ZERO);
      expect(adapter.apply).toHaveBeenCalledOnce();
    });

    it("should do nothing when no node is selected", () => {
      const adapter = makeAdapter(SNAPSHOT);
      const { duplicate } = renderClipboard(adapter, ["e1"]);
      expect(duplicate(xy.construct(30, 0))).toBeNull();
      expect(adapter.apply).not.toHaveBeenCalled();
    });

    it("should do nothing when the snapshot is unavailable", () => {
      const adapter = makeAdapter(null);
      const { duplicate } = renderClipboard(adapter, ["a"]);
      expect(duplicate(xy.construct(30, 0))).toBeNull();
      expect(adapter.apply).not.toHaveBeenCalled();
    });
  });

  describe("menu triggers", () => {
    const SNAPSHOT: Diagram.Snapshot<Node, Edge> = {
      nodes: [node("a", xy.ZERO), node("b", xy.construct(10, 20))],
      edges: [edge("e1", "a", "b")],
      configs: {},
    };

    const containers: HTMLDivElement[] = [];

    const stubExecCommand = () => {
      const execCommand = vi.fn<(command: string) => boolean>(() => true);
      Object.defineProperty(document, "execCommand", {
        configurable: true,
        value: execCommand,
      });
      return execCommand;
    };

    const makeContainer = (): RefObject<HTMLDivElement | null> => {
      const el = document.createElement("div");
      el.tabIndex = -1;
      document.body.appendChild(el);
      containers.push(el);
      return { current: el };
    };

    // jsdom implements neither constructor the synthetic-paste fallback uses.
    const stubSyntheticClipboard = () => {
      class DataTransferStub {
        private readonly data = new Map<string, string>();
        setData(type: string, value: string): void {
          this.data.set(type, value);
        }
        getData(type: string): string {
          return this.data.get(type) ?? "";
        }
      }
      class ClipboardEventStub extends Event {
        readonly clipboardData: DataTransferStub | null;
        constructor(
          type: string,
          init?: EventInit & { clipboardData?: DataTransferStub },
        ) {
          super(type, init);
          this.clipboardData = init?.clipboardData ?? null;
        }
      }
      vi.stubGlobal("DataTransfer", DataTransferStub);
      vi.stubGlobal("ClipboardEvent", ClipboardEventStub);
    };

    const listenForPaste = (container: RefObject<HTMLDivElement | null>): string[] => {
      const seen: string[] = [];
      container.current?.addEventListener("paste", (e) => {
        const data = (e as unknown as { clipboardData: DataTransfer | null })
          .clipboardData;
        seen.push(data?.getData(MIME) ?? "");
      });
      return seen;
    };

    afterEach(() => {
      Reflect.deleteProperty(document, "execCommand");
      containers.splice(0).forEach((el) => el.remove());
      vi.unstubAllGlobals();
    });

    it("should focus the container and fire a native copy", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const { copy } = renderClipboard(makeAdapter(SNAPSHOT), ["a"], { container });
      copy();
      expect(document.activeElement).toBe(container.current);
      expect(execCommand).toHaveBeenCalledWith("copy");
    });

    it("should clear an existing text selection before firing", () => {
      const execCommand = stubExecCommand();
      const removeAllRanges = vi.fn();
      vi.spyOn(window, "getSelection").mockReturnValue({
        toString: () => "",
        removeAllRanges,
      } as unknown as Selection);
      const container = makeContainer();
      const { copy } = renderClipboard(makeAdapter(SNAPSHOT), ["a"], { container });
      copy();
      expect(removeAllRanges).toHaveBeenCalled();
      expect(execCommand).toHaveBeenCalledWith("copy");
    });

    it("should do nothing without a container", () => {
      const execCommand = stubExecCommand();
      const { copy } = renderClipboard(makeAdapter(SNAPSHOT), ["a"]);
      copy();
      expect(execCommand).not.toHaveBeenCalled();
    });

    it("should remove what cut's copy event wrote", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const adapter = makeAdapter(SNAPSHOT);
      const clipboard = renderClipboard(adapter, ["a", "b", "e1"], { container });
      const { event, store } = fakeClipboardEvent();
      execCommand.mockImplementation(() => {
        clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.cut();
      expect(store.has(MIME)).toBe(true);
      expect(adapter.remove).toHaveBeenCalledWith({
        nodes: ["a", "b"],
        edges: ["e1"],
      });
    });

    it("should not remove when cut's copy event writes nothing", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const adapter = makeAdapter(SNAPSHOT);
      const clipboard = renderClipboard(adapter, [], { container });
      const { event, store } = fakeClipboardEvent();
      execCommand.mockImplementation(() => {
        clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.cut();
      expect(store.has(MIME)).toBe(false);
      expect(adapter.remove).not.toHaveBeenCalled();
    });

    it("should never remove on a copy trigger", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const adapter = makeAdapter(SNAPSHOT);
      const clipboard = renderClipboard(adapter, ["a", "b", "e1"], { container });
      const { event, store } = fakeClipboardEvent();
      execCommand.mockImplementation(() => {
        clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.copy();
      expect(store.has(MIME)).toBe(true);
      expect(adapter.remove).not.toHaveBeenCalled();
    });

    it("should not remove on a copy after a cut completes", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const adapter = makeAdapter(SNAPSHOT);
      const clipboard = renderClipboard(adapter, ["a", "b", "e1"], { container });
      const { event } = fakeClipboardEvent();
      execCommand.mockImplementation(() => {
        clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.cut();
      expect(adapter.remove).toHaveBeenCalledTimes(1);
      const { event: second } = fakeClipboardEvent();
      clipboard.onCopy(second, xy.ZERO);
      expect(adapter.remove).toHaveBeenCalledTimes(1);
    });

    it("should not remove on a copy after a cut throws", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const adapter = makeAdapter(SNAPSHOT);
      const clipboard = renderClipboard(adapter, ["a", "b", "e1"], { container });
      execCommand.mockImplementation(() => {
        throw new Error("denied");
      });
      expect(() => clipboard.cut()).toThrow("denied");
      const { event, store } = fakeClipboardEvent();
      clipboard.onCopy(event, xy.ZERO);
      expect(store.has(MIME)).toBe(true);
      expect(adapter.remove).not.toHaveBeenCalled();
    });

    it("should fire a native paste", () => {
      const execCommand = stubExecCommand();
      const container = makeContainer();
      const { paste } = renderClipboard(makeAdapter(SNAPSHOT), [], { container });
      paste();
      expect(execCommand).toHaveBeenCalledWith("paste");
    });

    it("should replay the last copied payload when the native paste is refused", () => {
      const execCommand = stubExecCommand();
      stubSyntheticClipboard();
      const container = makeContainer();
      const clipboard = renderClipboard(makeAdapter(SNAPSHOT), ["a", "e1"], {
        container,
      });
      const { event } = fakeClipboardEvent();
      execCommand.mockImplementation((command) => {
        if (command !== "copy") return false;
        clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.copy();
      const seen = listenForPaste(container);
      clipboard.paste();
      expect(seen).toHaveLength(1);
      const payload = JSON.parse(seen[0]);
      expect(payload.nodes.map((n: { key: string }) => n.key)).toEqual(["a"]);
      expect(payload.edges.map((e: { key: string }) => e.key)).toEqual(["e1"]);
    });

    it("should not replay when the native paste succeeds", () => {
      const execCommand = stubExecCommand();
      stubSyntheticClipboard();
      const container = makeContainer();
      const clipboard = renderClipboard(makeAdapter(SNAPSHOT), ["a"], { container });
      const { event } = fakeClipboardEvent();
      execCommand.mockImplementation((command) => {
        if (command === "copy") clipboard.onCopy(event, xy.ZERO);
        return true;
      });
      clipboard.copy();
      const seen = listenForPaste(container);
      clipboard.paste();
      expect(seen).toHaveLength(0);
    });

    it("should not replay before anything was copied", () => {
      const execCommand = stubExecCommand();
      stubSyntheticClipboard();
      execCommand.mockImplementation(() => false);
      const container = makeContainer();
      const { paste } = renderClipboard(makeAdapter(SNAPSHOT), [], { container });
      const seen = listenForPaste(container);
      paste();
      expect(seen).toHaveLength(0);
    });

    it("should compile only while the DOM standard defines execCommand", () => {
      // Trips the type-check when TS drops execCommand from lib.dom, the signal that
      // browsers removed it and the triggers need a new mechanism.
      const canary: Pick<Document, "execCommand"> = document;
      expect(canary).toBe(document);
    });
  });
});

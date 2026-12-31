// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import type { ComponentType, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { clipboard } from "@/clipboard";

const MIME = "web application/spec+json";

// jsdom implements neither constructor that the synthetic paste uses.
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
  readonly clipboardData: DataTransferStub;
  constructor(type: string, init: { clipboardData: DataTransferStub }) {
    super(type, { bubbles: true });
    this.clipboardData = init.clipboardData;
  }
}

describe("clipboard.useTriggers", () => {
  let el: HTMLDivElement;
  let execCommand: ReturnType<typeof vi.fn<(command: string) => boolean>>;

  beforeEach(() => {
    el = document.createElement("div");
    el.tabIndex = -1;
    document.body.appendChild(el);
    execCommand = vi.fn<(command: string) => boolean>(() => true);
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: execCommand,
    });
    vi.stubGlobal("DataTransfer", DataTransferStub);
    vi.stubGlobal("ClipboardEvent", ClipboardEventStub);
  });

  afterEach(() => {
    el.remove();
    Reflect.deleteProperty(document, "execCommand");
    vi.unstubAllGlobals();
  });

  const use = (
    container: { current: HTMLElement | null } | undefined = { current: el },
    props: Pick<clipboard.UseTriggersProps, "takesText" | "onBlocked"> = {},
  ) =>
    renderHook(() => clipboard.useTriggers({ mime: MIME, container, ...props })).result
      .current;

  const pasted = (type: string = MIME): string[] => {
    const seen: string[] = [];
    el.addEventListener("paste", (e) =>
      seen.push((e as unknown as ClipboardEventStub).clipboardData.getData(type)),
    );
    return seen;
  };

  it("should copy from the element with the focus on it", () => {
    use().copy();
    expect(document.activeElement).toBe(el);
    expect(execCommand).toHaveBeenCalledWith("copy");
  });

  it("should do nothing without an element", () => {
    const { copy, cut, paste } = use({ current: null });
    copy();
    cut();
    paste();
    expect(execCommand).not.toHaveBeenCalled();
  });

  it("should tell a cut from a copy only while it copies", () => {
    const triggers = use();
    const seen: boolean[] = [];
    execCommand.mockImplementation(() => {
      seen.push(triggers.isCutting());
      return true;
    });
    triggers.copy();
    triggers.cut();
    triggers.copy();
    expect(seen).toEqual([false, true, false]);
    expect(triggers.isCutting()).toBe(false);
  });

  it("should not count as a cut after a cut throws", () => {
    const triggers = use();
    execCommand.mockImplementation(() => {
      throw new Error("denied");
    });
    expect(() => triggers.cut()).toThrow("denied");
    expect(triggers.isCutting()).toBe(false);
  });

  it("should paste the remembered payload when the browser refuses to paste", () => {
    const { paste, remember } = use();
    execCommand.mockReturnValue(false);
    const seen = pasted();
    remember("cells");
    paste();
    expect(seen).toEqual(["cells"]);
  });

  it("should paste nothing when nothing was copied", () => {
    execCommand.mockReturnValue(false);
    const seen = pasted();
    use().paste();
    expect(seen).toEqual([]);
  });

  describe("two elements", () => {
    const pasteInAnother = (
      wrapper?: ComponentType<PropsWithChildren>,
      otherMime = MIME,
    ): string[] => {
      const from = { current: document.createElement("div") };
      const { result } = renderHook(
        () => ({
          first: clipboard.useTriggers({ mime: otherMime, container: from }),
          second: clipboard.useTriggers({ mime: MIME, container: { current: el } }),
        }),
        { wrapper },
      );
      execCommand.mockReturnValue(false);
      const seen = pasted();
      result.current.first.remember("cells");
      result.current.second.paste();
      return seen;
    };

    it("should paste in one what another copied", () => {
      expect(pasteInAnother(clipboard.Provider)).toEqual(["cells"]);
    });

    it("should not paste another kind of content", () => {
      expect(pasteInAnother(clipboard.Provider, "web application/other")).toEqual([]);
    });

    it("should keep the copies apart without a provider", () => {
      expect(pasteInAnother()).toEqual([]);
    });
  });

  it("should leave the paste to a browser that allows it", () => {
    const { paste, remember } = use();
    const seen = pasted();
    remember("cells");
    paste();
    expect(seen).toEqual([]);
  });

  describe("text of another program", () => {
    const TEXT = "text/plain";
    const readText = vi.fn<() => Promise<string>>();

    beforeEach(() => {
      readText.mockReset();
      execCommand.mockReturnValue(false);
      vi.stubGlobal("navigator", { clipboard: { readText } });
    });

    const setup = () => {
      const onBlocked = vi.fn();
      const triggers = use({ current: el }, { takesText: true, onBlocked });
      return { ...triggers, onBlocked, payloads: pasted(), texts: pasted(TEXT) };
    };

    it("should paste the last copy while its text is on the clipboard", async () => {
      readText.mockResolvedValue("1\t2");
      const { paste, remember, payloads, onBlocked } = setup();
      remember("cells", "1\t2");
      paste();
      await vi.waitFor(() => expect(payloads).toEqual(["cells"]));
      expect(onBlocked).not.toHaveBeenCalled();
    });

    it("should paste a text that something else copied after it", async () => {
      readText.mockResolvedValue("PT-101");
      const { paste, remember, payloads, texts } = setup();
      remember("cells", "1\t2");
      paste();
      await vi.waitFor(() => expect(texts).toEqual(["PT-101"]));
      expect(payloads).toEqual([""]);
    });

    describe("with a copy of another kind", () => {
      const OTHER = "web application/other";

      const setupKinds = () => {
        const { result } = renderHook(
          () => ({
            cells: clipboard.useTriggers({
              mime: MIME,
              container: { current: el },
              takesText: true,
            }),
            nodes: clipboard.useTriggers({ mime: OTHER }),
          }),
          { wrapper: clipboard.Provider },
        );
        const seen = { cells: pasted(), nodes: pasted(OTHER), texts: pasted(TEXT) };
        return { ...result.current, seen };
      };

      it("should give the payload of the copy that wrote the text", async () => {
        readText.mockResolvedValue("2 nodes");
        const { cells, nodes, seen } = setupKinds();
        cells.remember("cells", "1\t2");
        nodes.remember("nodes", "2 nodes");
        cells.paste();
        await vi.waitFor(() => expect(seen.texts).toEqual(["2 nodes"]));
        expect(seen).toMatchObject({ cells: [""], nodes: ["nodes"] });
      });

      it("should give the newest of two copies with the same text", async () => {
        readText.mockResolvedValue("1");
        const { cells, nodes, seen } = setupKinds();
        cells.remember("old", "1");
        nodes.remember("nodes", "1");
        cells.remember("new", "1");
        cells.paste();
        await vi.waitFor(() => expect(seen.cells).toEqual(["new"]));
        expect(seen.nodes).toEqual([""]);
      });
    });

    it("should paste the last copy when the browser refuses to read", async () => {
      readText.mockRejectedValue(new DOMException("denied", "NotAllowedError"));
      const { paste, remember, payloads, onBlocked } = setup();
      remember("cells", "1\t2");
      paste();
      await vi.waitFor(() => expect(payloads).toEqual(["cells"]));
      expect(onBlocked).not.toHaveBeenCalled();
    });

    it("should say so when it can read nothing and copied nothing", async () => {
      readText.mockRejectedValue(new DOMException("denied", "NotAllowedError"));
      const { paste, payloads, onBlocked } = setup();
      paste();
      await vi.waitFor(() => expect(onBlocked).toHaveBeenCalledOnce());
      expect(payloads).toEqual([]);
    });

    it("should paste the last copy on a page with no clipboard to read", async () => {
      vi.stubGlobal("navigator", {});
      const { paste, remember, payloads } = setup();
      remember("cells", "1\t2");
      paste();
      await vi.waitFor(() => expect(payloads).toEqual(["cells"]));
    });

    it("should not read when the browser pastes itself", () => {
      execCommand.mockReturnValue(true);
      setup().paste();
      expect(readText).not.toHaveBeenCalled();
    });

    it("should not read for a handler that takes no text", () => {
      const { paste, remember } = use();
      const payloads = pasted();
      remember("cells", "1\t2");
      paste();
      expect(payloads).toEqual(["cells"]);
      expect(readText).not.toHaveBeenCalled();
    });
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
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
  ) =>
    renderHook(() => clipboard.useTriggers({ mime: MIME, container })).result.current;

  const pasted = (): string[] => {
    const seen: string[] = [];
    el.addEventListener("paste", (e) =>
      seen.push((e as unknown as ClipboardEventStub).clipboardData.getData(MIME)),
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

  it("should leave the paste to a browser that allows it", () => {
    const { paste, remember } = use();
    const seen = pasted();
    remember("cells");
    paste();
    expect(seen).toEqual([]);
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Pluto } from "@/pluto";

const MIME = "web application/spec+json";

const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
  <Pluto.Provider workerEnabled={false}>{children}</Pluto.Provider>
);

class PasteStub extends Event {
  readonly clipboardData: Map<string, string>;
  constructor(type: string, init: { clipboardData: Map<string, string> }) {
    super(type, { bubbles: true });
    this.clipboardData = init.clipboardData;
  }
}

describe("Pluto.Provider", () => {
  afterEach(() => {
    Reflect.deleteProperty(document, "execCommand");
    vi.unstubAllGlobals();
  });

  it("should let a menu paste in one element what another copied", () => {
    // Stands in for a browser that refuses to paste for a page.
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: () => false,
    });
    vi.stubGlobal(
      "DataTransfer",
      class extends Map<string, string> {
        setData = (type: string, value: string) => void this.set(type, value);
      },
    );
    vi.stubGlobal("ClipboardEvent", PasteStub);
    const from = { current: document.createElement("div") };
    const to = { current: document.createElement("div") };
    const onPaste = vi.fn();
    to.current.addEventListener("paste", (e) =>
      onPaste((e as unknown as PasteStub).clipboardData.get(MIME)),
    );
    const { result } = renderHook(
      () => ({
        from: clipboard.useTriggers({ mime: MIME, container: from }),
        to: clipboard.useTriggers({ mime: MIME, container: to }),
      }),
      { wrapper: Wrapper },
    );
    result.current.from.remember("cells");
    result.current.to.paste();
    expect(onPaste).toHaveBeenCalledExactlyOnceWith("cells");
  });
});

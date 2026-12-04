// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/test";
import { renderAether } from "@/testutil/renderAether";
import { SYNNAX_LIGHT } from "@/theming/base/theme";

const { Leaf } = aetherTest;

const FONT_URLS = [{ name: "Inter Four", url: "inter-400.woff2" }];

describe("theming.Provider", () => {
  it("reports no error when the host has no font registry", async () => {
    vi.stubGlobal("FontFace", undefined);
    const h = renderAether(Leaf, {
      state: {},
      theming: { theme: SYNNAX_LIGHT, fontURLs: FONT_URLS },
    });
    await sleep.sleep(TimeSpan.milliseconds(20));
    expect(h.providers.status?.state.statuses).toHaveLength(0);
  });

  const stubFontFace = (): Array<string | BufferSource> => {
    const sources: Array<string | BufferSource> = [];
    vi.stubGlobal(
      "FontFace",
      class {
        constructor(_: string, source: string | BufferSource) {
          sources.push(source);
        }
        async load(): Promise<void> {}
      },
    );
    vi.stubGlobal("fonts", { add: vi.fn() });
    return sources;
  };

  const loadSources = async (url: string): Promise<Array<string | BufferSource>> => {
    const sources = stubFontFace();
    renderAether(Leaf, {
      state: {},
      theming: { theme: SYNNAX_LIGHT, fontURLs: [{ name: "Inter Four", url }] },
    });
    await expect.poll(() => sources.length).toBe(1);
    return sources;
  };

  it("loads a font from a data URL as bytes", async () => {
    const sources = await loadSources("data:font/woff2;base64,AQID/w==");
    expect(sources[0]).toEqual(new Uint8Array([1, 2, 3, 255]));
  });

  it("loads a font from any other address by its URL", async () => {
    const sources = await loadSources("inter-400.woff2");
    expect(sources[0]).toEqual("url(inter-400.woff2)");
  });

  it("reports no error when a data URL holds malformed base64", async () => {
    stubFontFace();
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    const h = renderAether(Leaf, {
      state: {},
      theming: {
        theme: SYNNAX_LIGHT,
        fontURLs: [{ name: "Inter Four", url: "data:font/woff2;base64,*" }],
      },
    });
    await expect.poll(() => consoleError.mock.calls.length).toBe(1);
    expect(h.providers.status?.state.statuses).toHaveLength(0);
    consoleError.mockRestore();
  });
});

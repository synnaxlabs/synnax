// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { z } from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { type Theme, themeZ } from "@/theming/base/theme";

const CONTEXT_KEY = "pluto-theming-context";

export const fontSpecZ = z.object({
  name: z.string(),
  url: z.string(),
});

const providerStateZ = z.object({
  theme: themeZ,
  fontURLs: z.array(fontSpecZ),
});

export class Provider extends aether.Composite<typeof providerStateZ> {
  static readonly TYPE: string = "theming.Provider";
  static readonly z = providerStateZ;
  schema = Provider.z;

  afterUpdate(ctx: aether.Context): void {
    const v = ctx.getOptional<Theme>(CONTEXT_KEY);
    if (v != null && this.state.theme.key === this.prevState.theme.key) return;
    ctx.set(CONTEXT_KEY, this.state.theme);
    const runAsync = status.useErrorHandler(ctx);
    runAsync(async () => {
      await this.loadFonts();
    }, "failed to load theme fonts");
  }

  private async loadFonts(): Promise<void> {
    // Hosts without a font registry (jsdom, some worker runtimes) have no FontFace.
    // A throw reports an error that re-renders consumers, looping any that suspend.
    if (typeof FontFace === "undefined") return;
    await Promise.all(
      this.state.fontURLs.map(async ({ name, url }) => {
        try {
          const face = new FontFace(name, fontSource(url));
          await face.load();
          // @ts-expect-error - font loading
          self.fonts.add(face);
        } catch (e) {
          console.error(e);
        }
      }),
    );
  }
}

// Edge 158 on Windows freezes a worker that loads a font from a data URL, then crashes
// the tab. The library build inlines each font as one, so pass its bytes instead.
const fontSource = (url: string): string | Uint8Array<ArrayBuffer> => {
  const prefix = /^data:[^,]*;base64,/.exec(url);
  if (prefix == null) return `url(${url})`;
  return Uint8Array.from(atob(url.slice(prefix[0].length)), (c) => c.charCodeAt(0));
};

export const use = (ctx: aether.Context): Theme => ctx.get<Theme>(CONTEXT_KEY);

export const REGISTRY: aether.ComponentRegistry = {
  [Provider.TYPE]: Provider,
};

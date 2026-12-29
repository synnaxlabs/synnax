// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";

const CONTEXT_KEY = aether.createContextKey<theme.Theme>("pluto-theming-context");

// A ligature in Geist Mono is one cell wide, so it breaks a fixed character grid.
const DESCRIPTORS: FontFaceDescriptors = { featureSettings: '"liga" 0' };
// The face loads the variable font, so it spans every weight.
const TABULAR_DESCRIPTORS: FontFaceDescriptors = {
  featureSettings: '"liga" 0, "tnum" 1',
  weight: "100 900",
};

export const fontSpecZ = z.object({
  name: z.string(),
  url: z.string(),
  /** If true, the face draws digits at one width. */
  tabular: z.boolean().default(false),
  /** Pins a variable font to one weight, as if it were that static weight. */
  weight: z.number().optional(),
});
export interface FontSpec extends z.input<typeof fontSpecZ> {}

const providerStateZ = z.object({
  theme: theme.themeZ,
  fontURLs: z.array(fontSpecZ),
});

export class Provider extends aether.Composite<typeof providerStateZ> {
  static readonly TYPE: string = "theming.Provider";
  static readonly z = providerStateZ;
  override schema = Provider.z;
  // The font set outlives the provider, so the provider deletes the faces it added. A
  // reload with the same specs reuses their faces and fetches nothing.
  private readonly faces = new Map<string, LoadedFace>();

  override afterUpdate(ctx: aether.Context): void {
    if (
      ctx.wasSetPreviously(CONTEXT_KEY) &&
      this.state.theme.key === this.prevState.theme.key
    )
      return;
    ctx.set(CONTEXT_KEY, this.state.theme);
    const runAsync = status.useErrorHandler(ctx);
    runAsync(async () => {
      await this.loadFonts(ctx);
    }, "Failed to load theme fonts");
  }

  private async loadFonts(ctx: aether.Context): Promise<void> {
    // Hosts without a font registry (jsdom, some worker runtimes) have no FontFace.
    // A throw reports an error that re-renders consumers, looping any that suspend.
    if (typeof FontFace === "undefined" || this.state.fontURLs.length === 0) return;
    const fonts = fontSet();
    const keys = new Set<string>();
    const loads = this.state.fontURLs.map((spec) => {
      const key = JSON.stringify(spec);
      keys.add(key);
      return (this.faces.get(key) ?? this.loadFace(fonts, key, spec)).load;
    });
    for (const [key, loaded] of this.faces)
      if (!keys.has(key)) this.deleteFace(fonts, key, loaded);
    await Promise.all(loads);
    if (this.deleted) return;
    // Text drawn before the fonts loaded has fallback glyphs. A new theme value makes
    // its consumers draw again.
    ctx.set(CONTEXT_KEY, { ...this.state.theme });
    this.propagate();
  }

  private loadFace(
    fonts: FontFaceSet,
    key: string,
    { name, url, tabular, weight }: z.infer<typeof fontSpecZ>,
  ): LoadedFace {
    let descriptors = tabular ? TABULAR_DESCRIPTORS : DESCRIPTORS;
    if (weight != null) descriptors = { ...descriptors, weight: weight.toString() };
    const face = new FontFace(name, `url(${url})`, descriptors);
    const loaded: LoadedFace = { face: null, load: Promise.resolve() };
    loaded.load = (async () => {
      try {
        await face.load();
      } catch (e) {
        console.error(e);
        // The next reload tries the face again.
        if (this.faces.get(key) === loaded) this.faces.delete(key);
        return;
      }
      // The provider dropped the face while it loaded.
      if (this.faces.get(key) !== loaded) return;
      loaded.face = face;
      fonts.add(face);
    })();
    this.faces.set(key, loaded);
    return loaded;
  }

  private deleteFace(fonts: FontFaceSet, key: string, loaded: LoadedFace): void {
    if (loaded.face != null) fonts.delete(loaded.face);
    this.faces.delete(key);
  }

  override afterDelete(): void {
    if (this.faces.size === 0) return;
    const fonts = fontSet();
    for (const [key, loaded] of this.faces) this.deleteFace(fonts, key, loaded);
  }
}

interface LoadedFace {
  /** Null until the face loads. */
  face: FontFace | null;
  load: Promise<void>;
}

// The provider runs in a worker, or on the main thread with in-process comms. A canvas
// draws only with the faces in the font set of its own scope. Each supported browser
// has a font set in a worker, so a host without one is an error.
const fontSet = (): FontFaceSet => {
  if (typeof document !== "undefined") return document.fonts;
  if (
    typeof FontFaceSet !== "undefined" &&
    "fonts" in self &&
    self.fonts instanceof FontFaceSet
  )
    return self.fonts;
  throw new Error("This worker has no font set. Canvas text uses a fallback font.");
};

export const use = (ctx: aether.Context): theme.Theme => ctx.get(CONTEXT_KEY);

export const REGISTRY: aether.ComponentRegistry = {
  [Provider.TYPE]: Provider,
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming as Base } from "@synnaxlabs/lyra/theming";
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import type { aether } from "@/aether/aether";
import { render } from "@/testutil";
import { recordFontLoads } from "@/testutil/internal";
import { Theming } from "@/theming";
import { theming } from "@/theming/aether";

const WIDTH = 400;
const HEIGHT = 60;

// The total alpha of the ink that the text draws.
const ink = (font: string): number => {
  const ctx = new OffscreenCanvas(WIDTH, HEIGHT).getContext("2d");
  if (ctx == null) throw new Error("no 2d context");
  ctx.font = font;
  ctx.fillStyle = "#000000";
  ctx.fillText("Pressure 14:05:30 Valve OPEN", 4, 40);
  const { data } = ctx.getImageData(0, 0, WIDTH, HEIGHT);
  let total = 0;
  for (let i = 3; i < data.length; i += 4) total += data[i];
  return total;
};

const loaded = (family: string): boolean =>
  Array.from(document.fonts).some(
    (f) => f.family.includes(family) && f.status === "loaded",
  );

const findProvider = (node: aether.Component): theming.Provider | null => {
  if (node instanceof theming.Provider) return node;
  if (!("children" in node)) return null;
  for (const child of (node as aether.Composite<never>).children) {
    const found = findProvider(child);
    if (found != null) return found;
  }
  return null;
};

const countFaces = (family: string): number =>
  Array.from(document.fonts).filter((f) => f.family.includes(family)).length;

describe("Theming.Provider", () => {
  it("should keep one face of each font when the theme changes", async () => {
    const loads = recordFontLoads();
    let toggle = (): void => {};
    const Toggle = () => {
      toggle = Base.useContext().toggleTheme;
      return null;
    };
    const { root } = render(
      <Theming.Provider>
        <Toggle />
      </Theming.Provider>,
      { theming: false },
    );
    await expect.poll(() => loads.length).toBe(11);
    await Promise.allSettled(loads);
    await expect.poll(() => countFaces("Inter Seven")).toBe(1);
    const provider = findProvider(root);
    if (provider == null) throw new Error("no theming provider");
    const before = provider.state.theme.key;
    // The provider starts each load when it takes the new theme.
    act(() => toggle());
    await waitFor(() => expect(provider.state.theme.key).not.toBe(before));
    expect(loads).toHaveLength(11);
    expect(countFaces("Inter Seven")).toBe(1);
  });

  it("should draw each Inter weight heavier than the one below it", async () => {
    const loads = recordFontLoads();
    render(
      <Theming.Provider>
        <div />
      </Theming.Provider>,
      { theming: false },
    );
    const faces: Array<[number, string]> = [
      [700, "Inter Seven"],
      [800, "Inter Eight"],
      [900, "Inter Nine"],
    ];
    // A busy runner can take more than a poll's timeout to load the files.
    await expect.poll(() => loads.length).toBeGreaterThanOrEqual(faces.length);
    await Promise.allSettled(loads);
    await expect.poll(() => faces.every(([, family]) => loaded(family))).toBe(true);
    const inks = faces.map(([weight, family]) => ink(`${weight} 24px ${family}`));
    expect(inks[1]).toBeGreaterThan(inks[0]);
    expect(inks[2]).toBeGreaterThan(inks[1]);
  });

  it("should keep the loaded fonts and load a failed one again on the next theme", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    let failing = true;
    const loads: string[] = [];
    class FlakyFontFace extends FontFace {
      override async load(): Promise<FontFace> {
        loads.push(this.family);
        if (failing && this.family.includes("Inter Seven"))
          throw new Error("failed to fetch the font");
        return await super.load();
      }
    }
    vi.stubGlobal("FontFace", FlakyFontFace);
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    let toggle = (): void => {};
    const Toggle = () => {
      toggle = Base.useContext().toggleTheme;
      return null;
    };
    const { root } = render(
      <Theming.Provider>
        <Toggle />
      </Theming.Provider>,
      { theming: false },
    );
    // A busy runner can take more than a poll's timeout to load the files.
    await expect
      .poll(() => loaded("Inter Six") && error.mock.calls.length > 0)
      .toBe(true);
    expect(countFaces("Inter Seven")).toBe(0);
    const provider = findProvider(root);
    if (provider == null) throw new Error("no theming provider");
    const before = provider.state.theme.key;
    failing = false;
    act(() => toggle());
    await waitFor(() => expect(provider.state.theme.key).not.toBe(before));
    await expect.poll(() => loaded("Inter Seven")).toBe(true);
    expect(countFaces("Inter Six")).toBe(1);
    expect(loads.filter((family) => family.includes("Inter Six"))).toHaveLength(1);
    expect(loads.filter((family) => family.includes("Inter Seven"))).toHaveLength(2);
  });
});

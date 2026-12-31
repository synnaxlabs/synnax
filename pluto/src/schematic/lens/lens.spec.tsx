// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, TimeSpan } from "@synnaxlabs/x";
import { act, render, type RenderResult } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Lens } from "@/schematic/lens";
import { fade } from "@/vis/fade/aether";

interface PartProps {
  id: string;
  facts: Lens.Facts;
}

const Part = ({ id, facts }: PartProps): ReactElement => {
  Lens.useReport(id, facts);
  const faded = Lens.useFaded(id);
  const hover = Lens.useHover();
  return (
    <button onClick={() => hover(id)} onDoubleClick={() => hover(null)}>
      {faded ? "faded" : "bright"}
    </button>
  );
};

const Lines = ({ keys }: { keys: string[] }): ReactElement => (
  <output>{[...Lens.useFadedKeys(keys)].join(",")}</output>
);

const PARTS: Record<string, Lens.Facts> = {
  active: { active: true },
  control: { control: true },
  reading: { reading: true },
  offNominal: { reading: true, offNominal: true },
  lost: { lost: true },
  tank: {},
};

interface ViewProps {
  lens: Lens.Key;
  facts?: Lens.Facts;
}

const One = ({ lens, facts = {} }: ViewProps): ReactElement => (
  <Lens.Provider lens={lens}>
    <Part id="a" facts={facts} />
  </Lens.Provider>
);

// Applies a color matrix to a color, as the Filter Effects spec defines it.
const applyMatrix = (m: number[], c: color.Color): color.Color => {
  const from = [...color.rgba1(c), 1];
  const to = (channel: number): number =>
    Math.round(
      from.reduce((sum, v, i) => sum + v * m[channel * 5 + i], 0) *
        (channel === 3 ? 1 : 255),
    );
  return [to(0), to(1), to(2), to(3)];
};

const REST = TimeSpan.seconds(1).milliseconds;

const wait = (ms: number): void =>
  act(() => {
    vi.advanceTimersByTime(ms);
  });

describe("Lens", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it.each<[Lens.Key, string[]]>([
    ["all", Object.keys(PARTS)],
    ["active", ["active", "offNominal", "lost"]],
    ["controls", ["control", "reading", "offNominal", "lost"]],
  ])("should keep the parts of the %s lens bright", (lens, expected) => {
    const { getAllByRole } = render(
      <Lens.Provider lens={lens}>
        {Object.entries(PARTS).map(([key, facts]) => (
          <Part key={key} id={key} facts={facts} />
        ))}
      </Lens.Provider>,
    );
    const keys = Object.keys(PARTS);
    const bright = getAllByRole("button").flatMap(({ textContent }, i) =>
      textContent === "bright" ? [keys[i]] : [],
    );
    expect(bright).toEqual(expected);
  });

  it("should fade nothing outside of a schematic", () => {
    const { getByRole } = render(<Part id="a" facts={{}} />);
    expect(getByRole("button").textContent).toBe("bright");
  });

  it("should fade a part one second after it comes to rest", () => {
    const { getByRole, rerender } = render(
      <One lens="active" facts={{ active: true }} />,
    );
    rerender(<One lens="active" />);
    wait(REST - 1);
    expect(getByRole("button").textContent).toBe("bright");
    wait(1);
    expect(getByRole("button").textContent).toBe("faded");
  });

  it("should keep a part bright through a short rest", () => {
    const { getByRole, rerender } = render(
      <One lens="active" facts={{ active: true }} />,
    );
    rerender(<One lens="active" />);
    wait(REST / 2);
    rerender(<One lens="active" facts={{ active: true }} />);
    wait(2 * REST);
    expect(getByRole("button").textContent).toBe("bright");
  });

  it("should brighten a part at once", () => {
    const { getByRole, rerender } = render(<One lens="active" />);
    expect(getByRole("button").textContent).toBe("faded");
    rerender(<One lens="active" facts={{ active: true }} />);
    expect(getByRole("button").textContent).toBe("bright");
  });

  it("should apply a new lens at once", () => {
    const facts = { active: true };
    const { getByRole, rerender } = render(<One lens="active" facts={facts} />);
    rerender(<One lens="controls" facts={facts} />);
    expect(getByRole("button").textContent).toBe("faded");
    rerender(<One lens="all" facts={facts} />);
    expect(getByRole("button").textContent).toBe("bright");
  });

  it("should show the part under the pointer at full strength", () => {
    const { getByRole } = render(<One lens="active" />);
    act(() => getByRole("button").click());
    expect(getByRole("button").textContent).toBe("bright");
    act(() => {
      getByRole("button").dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    });
    expect(getByRole("button").textContent).toBe("faded");
  });

  it("should render only the parts that a hover changes", () => {
    const { Counted, counts } = createRenderCounter();
    const { getAllByRole } = render(
      <Lens.Provider lens="active">
        {["a", "b", "c"].map((k) => (
          <Counted key={k} id={k}>
            <Part id={k} facts={{}} />
          </Counted>
        ))}
        <Counted id="lines">
          <Lines keys={["d", "e"]} />
        </Counted>
      </Lens.Provider>,
    );
    act(() => getAllByRole("button")[0].click());
    expect(Object.fromEntries(counts)).toEqual({ a: 1 });
    counts.clear();
    act(() => getAllByRole("button")[1].click());
    expect(Object.fromEntries(counts)).toEqual({ a: 1, b: 1 });
  });

  it.each([
    ["dark", theme.SYNNAX_DARK],
    ["light", theme.SYNNAX_LIGHT],
  ])("should fade a symbol, a line, and a value alike on the %s theme", (_, spec) => {
    const ground = theme.themeZ.parse(spec).colors.gray.l0;
    for (const hex of ["#ff0000", "#20a4f3", "#0a0a0a", "#f5f5f5"]) {
      const c = color.construct(hex);
      const value = color.over(fade.ink(c, true), ground, fade.STRENGTH);
      const line = /srgb, (#\w+) ([\d.]+)%, var\(--pluto-gray-l0\)/.exec(
        Lens.ink(c, true),
      );
      if (line == null) throw new Error("expected a mix with the ground");
      expect(color.over(line[1], ground, Number(line[2]) / 100)).toEqual(value);
      const symbol = applyMatrix(Lens.matrix(ground), c);
      [0, 1, 2].forEach((i) =>
        expect(Math.abs(symbol[i] - value[i]), hex).toBeLessThanOrEqual(1),
      );
    }
  });

  it("should return the faded keys, those that report nothing included", () => {
    const { getByRole } = render(
      <Lens.Provider lens="active">
        <Part id="a" facts={{ active: true }} />
        <Lines keys={["a", "b"]} />
      </Lens.Provider>,
    );
    expect(getByRole("status").textContent).toBe("b");
  });

  describe("focus", () => {
    const Focus = ({ parts }: { parts: ReadonlySet<string> | null }): null => {
      Lens.useFocus(parts);
      return null;
    };
    const view = (lens: Lens.Key, focus?: ReadonlySet<string> | null): ReactElement => (
      <Lens.Provider lens={lens}>
        <Part id="a" facts={{ active: true }} />
        <Part id="b" facts={{}} />
        <Lines keys={["a", "b"]} />
        {focus !== undefined && <Focus parts={focus} />}
      </Lens.Provider>
    );
    const fadedOf = (r: RenderResult): string | null =>
      r.getByRole("status").textContent;

    it.each<Lens.Key>(["all", "active"])(
      "should keep only its parts bright over the %s lens",
      (lens) => {
        expect(fadedOf(render(view(lens, new Set(["b"]))))).toBe("a");
      },
    );

    it.each([
      [false, ""],
      [true, "a"],
    ])(
      "should fade a lost part outside it with fadesLost %s: %j",
      (fadesLost, faded) => {
        const parts = new Set(["b"]);
        const LostFocus = (): null => {
          Lens.useFocus(parts, { fadesLost });
          return null;
        };
        const r = render(
          <Lens.Provider lens="all">
            <Part id="a" facts={{ lost: true }} />
            <Part id="b" facts={{}} />
            <Lines keys={["a", "b"]} />
            <LostFocus />
          </Lens.Provider>,
        );
        expect(fadedOf(r)).toBe(faded);
      },
    );

    it("should render only the parts that change between two of them", () => {
      const { Counted, counts } = createRenderCounter();
      // The parts keep their identity, so only the focus renders them again.
      const parts = ["a", "b", "c"].map((k) => (
        <Counted key={k} id={k}>
          <Part id={k} facts={{}} />
        </Counted>
      ));
      const focused = (...keys: string[]): ReactElement => (
        <Lens.Provider lens="all">
          {parts}
          <Focus parts={new Set(keys)} />
        </Lens.Provider>
      );
      const { rerender } = render(focused("a"));
      counts.clear();
      rerender(focused("a", "b"));
      expect(Object.fromEntries(counts)).toEqual({ b: 1 });
    });

    it("should give the lens back when it ends", () => {
      const r = render(view("active", new Set(["b"])));
      r.rerender(view("active", null));
      expect(fadedOf(r)).toBe("b");
      r.rerender(view("all", new Set(["b"])));
      r.rerender(view("all"));
      expect(fadedOf(r)).toBe("");
    });
  });

  it("should tell the lens in effect, a preview included", () => {
    const Key = (): ReactElement => <output>{Lens.useKey()}</output>;
    const outside = render(<Key />);
    expect(outside.getByRole("status").textContent).toBe("all");
    outside.unmount();
    const { getByRole, rerender } = render(
      <Lens.Provider lens="active">
        <Key />
      </Lens.Provider>,
    );
    expect(getByRole("status").textContent).toBe("active");
    rerender(
      <Lens.Provider lens="controls">
        <Key />
      </Lens.Provider>,
    );
    expect(getByRole("status").textContent).toBe("controls");
  });

  it.each<[string, Partial<Lens.LostProps>, boolean]>([
    ["fresh data", {}, false],
    ["stale data", { stale: true }, true],
    ["a deleted channel", { deleted: true }, true],
    ["no sample yet", { received: false }, true],
    ["no channel", { channel: 0, received: false }, false],
  ])("should tell whether %s is lost", (_, props, expected) => {
    const live = { channel: 1, stale: false, received: true, deleted: false };
    expect(Lens.isLost({ ...live, ...props })).toBe(expected);
  });
});

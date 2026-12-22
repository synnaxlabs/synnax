// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Lens } from "@/schematic/lens";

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

  it("should return the faded keys, those that report nothing included", () => {
    const { getByRole } = render(
      <Lens.Provider lens="active">
        <Part id="a" facts={{ active: true }} />
        <Lines keys={["a", "b"]} />
      </Lens.Provider>,
    );
    expect(getByRole("status").textContent).toBe("b");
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

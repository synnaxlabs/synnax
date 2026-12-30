// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type notation, TimeSpan } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { MultiEdit } from "@/platform/multiedit";
import { getInputItem, renderWithConsole } from "@/testutil";

interface Config {
  variant: "value" | "label";
  stalenessTimeout?: number;
  notation?: notation.Notation;
  precision?: number;
}

const FIELDS = new Map([
  ["value", new Set(["stalenessTimeout", "notation", "precision"])],
  ["label", new Set<string>()],
]);

const seconds = (count: number): number => Number(TimeSpan.seconds(count).valueOf());

/** Renders the sections for the configs, and returns the configs that an edit gives. */
const renderSections = async (...configs: Config[]) => {
  const onChange = vi.fn<(updates: Array<MultiEdit.Update<Config>>) => void>();
  const selection = MultiEdit.selection({
    configs: new Map(configs.map((config, i) => [`${i}`, config])),
    fields: FIELDS,
    onChange,
  });
  await renderWithConsole(
    <MultiEdit.TelemetrySections selection={selection} total={configs.length} />,
  );
  return () => onChange.mock.lastCall?.[0].map(({ next }) => next);
};

const inputOf = (label: string): HTMLInputElement => {
  const input = getInputItem(label).querySelector("input");
  assertDefined(input);
  return input;
};

const type = (label: string, value: string): void => {
  fireEvent.focus(inputOf(label));
  fireEvent.change(inputOf(label), { target: { value } });
  fireEvent.blur(inputOf(label));
};

describe("TelemetrySections", () => {
  it("should show and write the timeout of every element that has one", async () => {
    const edited = await renderSections(
      { variant: "value", stalenessTimeout: seconds(3) },
      { variant: "value", stalenessTimeout: seconds(3) },
    );
    expect(inputOf("Timeout").value).toBe("3s");
    type("Timeout", "7s");
    expect(edited()?.map((c) => c.stalenessTimeout)).toEqual([seconds(7), seconds(7)]);
  });

  it("should round a typed fraction to a whole precision", async () => {
    const edited = await renderSections({ variant: "value" });
    type("Precision", "2.6");
    expect(edited()).toEqual([{ variant: "value", precision: 3 }]);
  });

  it("should read an element with no value as the default", async () => {
    await renderSections(
      { variant: "value" },
      { variant: "value", stalenessTimeout: seconds(30), precision: 2 },
    );
    expect(inputOf("Timeout").value).toBe("30s");
    expect(inputOf("Precision").value).toBe("2");
  });

  it("should show Mixed and select no notation for fields that differ", async () => {
    await renderSections(
      {
        variant: "value",
        stalenessTimeout: seconds(3),
        notation: "scientific",
        precision: 4,
      },
      { variant: "value" },
    );
    for (const label of ["Timeout", "Precision"]) {
      expect(inputOf(label).value).toBe("");
      expect(inputOf(label).placeholder).toBe("Mixed");
    }
    expect(getInputItem("Notation").querySelector(".lyra--selected")).toBeNull();
  });

  it("should count the elements that a section edits, and hide one with none", async () => {
    await renderSections({ variant: "value" }, { variant: "label" });
    expect(screen.getAllByText("1 of 2")).toHaveLength(2);
    cleanup();
    await renderSections({ variant: "label" });
    expect(screen.queryByText("Staleness")).toBeNull();
    expect(screen.queryByText("Number format")).toBeNull();
  });
});

describe("Reach", () => {
  it("should tell how many of the elements a section edits", () => {
    const { container } = render(<MultiEdit.Reach count={2} total={5} />);
    expect(container.textContent).toBe("2 of 5");
  });

  it("should show nothing for a section that edits every element", () => {
    const { container } = render(<MultiEdit.Reach count={5} total={5} />);
    expect(container.textContent).toBe("");
  });
});

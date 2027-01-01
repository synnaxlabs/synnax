// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { fireEvent } from "@testing-library/react";
import type { ComponentProps, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Primitive } from "@/schematic/node/general/select/primitive";
import { Command } from "@/vis/command";

const OPTIONS = [
  { key: "a", name: "A", value: 7 },
  { key: "b", name: "B", value: 8 },
  { key: "c", name: "C", value: 9 },
];

interface SelectProps extends Omit<ComponentProps<typeof Primitive.Select>, "draft"> {
  /** The key of the option that the command channel reports. */
  value: string;
}

const Select = ({ value, ...rest }: SelectProps): ReactElement => (
  <Primitive.Select {...rest} draft={Command.useDraft<string>(value)} />
);

describe("select symbol draft", () => {
  const isDirty = (container: HTMLElement): boolean =>
    container
      .querySelector(".pluto-command-field")
      ?.classList.contains("pluto--dirty") ?? false;

  // The clicks run in the page. A Playwright click waits on the Vitest server, which a
  // busy machine can hold for the whole spec timeout.
  const sendB = async (onSend: (value: number) => void) => {
    const r = await renderThemed(
      <Select value="a" options={OPTIONS} onSend={onSend} />,
    );
    fireEvent.click(r.getByText("A", { exact: true }).element());
    const b = r.getByText("B", { exact: true });
    await expect.element(b).toBeInTheDocument();
    fireEvent.click(b.element());
    fireEvent.click(r.getByText("Set", { exact: true }).element());
    return r;
  };

  it("should keep the sent option until the target reports it", async () => {
    const onSend = vi.fn();
    const { container, getByText, rerender } = await sendB(onSend);
    expect(onSend).toHaveBeenCalledExactlyOnceWith(8);
    await expect.element(getByText("A", { exact: true })).not.toBeInTheDocument();
    expect(isDirty(container)).toBe(true);
    await rerender(<Select value="b" options={OPTIONS} onSend={onSend} />);
    expect(isDirty(container)).toBe(false);
  });

  it("should keep the edit through a new target when the option did not go out", async () => {
    const onSend = vi.fn(() => false);
    const { container, getByText, rerender } = await sendB(onSend);
    await rerender(<Select value="c" options={OPTIONS} onSend={onSend} />);
    await expect.element(getByText("B", { exact: true })).toBeInTheDocument();
    expect(isDirty(container)).toBe(true);
  });

  it("should follow the target once it reports another option", async () => {
    const onSend = vi.fn();
    const { container, getByText, rerender } = await sendB(onSend);
    await rerender(<Select value="c" options={OPTIONS} onSend={onSend} />);
    await expect.element(getByText("C", { exact: true })).toBeInTheDocument();
    expect(isDirty(container)).toBe(false);
  });
});

describe("select symbol corners", () => {
  it("should be square where the field meets Set, and round elsewhere", async () => {
    const { getByRole } = await renderThemed(
      <Primitive.Select
        draft={Command.previewDraft("a", true)}
        options={OPTIONS}
        onSend={vi.fn()}
      />,
    );
    const cornersOf = (name: string): string[] => {
      const button = getByRole("button", { name }).element();
      return ["left", "right"].map((side) =>
        computed(button, `border-top-${side}-radius`),
      );
    };
    const round = resolve("var(--pluto-border-radius)", "border-top-left-radius");
    expect(cornersOf("Option A")).toEqual([round, "0px"]);
    expect(cornersOf("Set")).toEqual(["0px", round]);
  });
});

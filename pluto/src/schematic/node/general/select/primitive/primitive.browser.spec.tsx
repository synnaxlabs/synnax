// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { fireEvent } from "@testing-library/react";
import type { ComponentProps, ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Primitive } from "@/schematic/node/general/select/primitive";
import { Command } from "@/vis/command";

const OPTIONS = [
  { key: "a", name: "A", value: 7 },
  { key: "b", name: "B", value: 8 },
  { key: "c", name: "C", value: 9 },
];

interface ClearProps {
  onClear: () => void;
}

interface SelectProps
  extends Omit<ComponentProps<typeof Primitive.Select>, "draft">, Partial<ClearProps> {
  /** The key of the option that the command channel reports. */
  value: string;
}

const CLEAR_COMMAND = "clear";

// Stands in for the Esc of a page, which clears its selection.
const Clear = ({ onClear }: ClearProps): null => {
  Shortcut.useCommand(CLEAR_COMMAND, onClear);
  return null;
};

// Esc closes an open list through the shortcut provider.
const Select = ({ value, onClear, ...rest }: SelectProps): ReactElement => (
  <Shortcut.Provider bindings={{ [CLEAR_COMMAND]: ["Escape"] }}>
    {onClear != null && <Clear onClear={onClear} />}
    <Primitive.Select {...rest} draft={Command.useDraft<string>(value)} />
  </Shortcut.Provider>
);

describe("select symbol draft", () => {
  const isDirty = (container: HTMLElement): boolean =>
    container
      .querySelector(".pluto-command-field")
      ?.classList.contains("pluto--dirty") ?? false;

  // The clicks run in the page. A Playwright click waits on the Vitest server, which a
  // busy machine can hold for the whole spec timeout.
  const pickB = async (onSend: (value: number) => void, onClear?: () => void) => {
    const r = await renderThemed(
      <Select value="a" options={OPTIONS} onSend={onSend} onClear={onClear} />,
    );
    fireEvent.click(r.getByText("A", { exact: true }).element());
    const b = r.getByText("B", { exact: true });
    await expect.element(b).toBeInTheDocument();
    fireEvent.click(b.element());
    return r;
  };

  const sendB = async (onSend: (value: number) => void) => {
    const r = await pickB(onSend);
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

  describe("Esc", () => {
    it("should drop a pick that waits, and show the last command", async () => {
      const onSend = vi.fn();
      const { container, getByText } = await pickB(onSend);
      await expect.element(getByText("A", { exact: true })).not.toBeInTheDocument();
      await userEvent.keyboard("{Escape}");
      await expect.element(getByText("A", { exact: true })).toBeInTheDocument();
      expect(isDirty(container)).toBe(false);
      expect(onSend).not.toHaveBeenCalled();
    });

    it("should only close an open list first", async () => {
      const { container, getByText } = await pickB(vi.fn());
      fireEvent.click(getByText("B", { exact: true }).element());
      await expect.element(getByText("C", { exact: true })).toBeInTheDocument();
      await userEvent.keyboard("{Escape}");
      await expect.element(getByText("C", { exact: true })).not.toBeInTheDocument();
      await expect.element(getByText("B", { exact: true })).toBeInTheDocument();
      expect(isDirty(container)).toBe(true);
      await userEvent.keyboard("{Escape}");
      await expect.element(getByText("A", { exact: true })).toBeInTheDocument();
      expect(isDirty(container)).toBe(false);
    });

    it("should keep a pick while a held Esc closes the list", async () => {
      const { container, getByText } = await pickB(vi.fn());
      fireEvent.click(getByText("B", { exact: true }).element());
      await expect.element(getByText("C", { exact: true })).toBeInTheDocument();
      await userEvent.keyboard("{Escape>5/}");
      await expect.element(getByText("C", { exact: true })).not.toBeInTheDocument();
      await expect.element(getByText("B", { exact: true })).toBeInTheDocument();
      expect(isDirty(container)).toBe(true);
    });

    it("should reach the commands around the field only once no pick waits", async () => {
      const onClear = vi.fn();
      const { container } = await pickB(vi.fn(), onClear);
      await userEvent.keyboard("{Escape}");
      await expect.poll(() => isDirty(container)).toBe(false);
      expect(onClear).not.toHaveBeenCalled();
      await userEvent.keyboard("{Escape}");
      expect(onClear).toHaveBeenCalledOnce();
    });

    it("should keep a command that is on its way", async () => {
      const { container, getByText } = await sendB(vi.fn());
      await userEvent.keyboard("{Escape}");
      await expect.element(getByText("B", { exact: true })).toBeInTheDocument();
      expect(isDirty(container)).toBe(true);
    });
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

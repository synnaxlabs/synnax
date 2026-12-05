// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { Dialog } from "@/dialog";
import { Select } from "@/select";
import { Triggers } from "@/triggers";

describe("Select.Item", () => {
  it("should render a collection of buttons", () => {
    const onChange = vi.fn();
    const c = render(
      <Select.Buttons value={1} onChange={onChange}>
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
        <Select.Item itemKey={3}>Option 3</Select.Item>
      </Select.Buttons>,
    );
    expect(c.getByText("Option 1")).toBeTruthy();
    expect(c.getByText("Option 2")).toBeTruthy();
    expect(c.getByText("Option 3")).toBeTruthy();
  });

  it("should mark the selected button with the selected class", () => {
    const c = render(
      <Select.Buttons value={1} onChange={vi.fn()}>
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
        <Select.Item itemKey={3}>Option 3</Select.Item>
      </Select.Buttons>,
    );
    expect(c.getByText("Option 1").closest("button")?.classList).toContain(
      "lyra--selected",
    );
    expect(c.getByText("Option 2").closest("button")?.classList).not.toContain(
      "lyra--selected",
    );
    expect(c.getByText("Option 3").closest("button")?.classList).not.toContain(
      "lyra--selected",
    );
  });

  it("should select no button for a required selection with no value", () => {
    const onChange = vi.fn<(next: number) => void>();
    const c = render(
      <Select.Buttons value={undefined} onChange={onChange}>
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
      </Select.Buttons>,
    );
    const buttons = c.getAllByRole("button");
    buttons.forEach((b) => expect(b.classList).not.toContain("lyra--selected"));
    fireEvent.click(c.getByText("Option 2"));
    expect(onChange).toHaveBeenCalledExactlyOnceWith(2, { clicked: 2 });
  });

  it("should render spaced text buttons by default", () => {
    const c = render(
      <Select.Buttons value={1} onChange={vi.fn()}>
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
      </Select.Buttons>,
    );
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--text");
    expect(group?.classList).not.toContain("lyra--pack");
    expect(c.getByText("Option 1").closest("button")?.classList).toContain(
      "lyra-btn--text",
    );
    expect(c.getByText("Option 2").closest("button")?.classList).toContain(
      "lyra-btn--text",
    );
  });

  it("should pack outlined buttons for the outlined variant", () => {
    const c = render(
      <Select.Buttons value={1} onChange={vi.fn()} variant="outlined">
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
      </Select.Buttons>,
    );
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--outlined");
    expect(group?.classList).toContain("lyra--pack");
    expect(c.getByText("Option 1").closest("button")?.classList).toContain(
      "lyra-btn--outlined",
    );
  });

  it("should space card buttons apart for the card variant", () => {
    const c = render(
      <Select.Buttons value={1} onChange={vi.fn()} variant="card">
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
      </Select.Buttons>,
    );
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--card");
    expect(group?.classList).not.toContain("lyra--pack");
    expect(c.getByText("Option 2").closest("button")?.classList).toContain(
      "lyra-btn--card",
    );
  });

  it("should forward layout and variant props to the button", () => {
    const c = render(
      <Select.Buttons value={1} onChange={vi.fn()}>
        <Select.Item itemKey={1} variant="outlined" y grow>
          Option 1
        </Select.Item>
      </Select.Buttons>,
    );
    const button = c.getByText("Option 1").closest("button");
    expect(button?.classList).toContain("lyra-btn--outlined");
    expect(button?.classList).toContain("lyra--direction-y");
    expect(button?.classList).toContain("lyra--grow");
  });

  it("should move the selection state when a button is clicked", () => {
    const C = () => {
      const [value, setValue] = useState(1);
      return (
        <Select.Buttons value={value} onChange={setValue}>
          <Select.Item itemKey={1}>Option 1</Select.Item>
          <Select.Item itemKey={2}>Option 2</Select.Item>
          <Select.Item itemKey={3}>Option 3</Select.Item>
        </Select.Buttons>
      );
    };
    const c = render(<C />);
    fireEvent.click(c.getByText("Option 2"));
    expect(c.getByText("Option 2").closest("button")?.classList).toContain(
      "lyra--selected",
    );
    expect(c.getByText("Option 1").closest("button")?.classList).not.toContain(
      "lyra--selected",
    );
    expect(c.getByText("Option 3").closest("button")?.classList).not.toContain(
      "lyra--selected",
    );
  });

  describe("keys", () => {
    const pressArrowDownEnter = (
      enableTriggers?: boolean,
    ): ReturnType<typeof vi.fn> => {
      const onChange = vi.fn();
      render(
        <Triggers.Provider>
          <Dialog.Frame visible>
            <Select.Buttons
              value={undefined}
              onChange={onChange}
              allowNone
              enableTriggers={enableTriggers}
            >
              <Select.Item itemKey={1}>Option 1</Select.Item>
              <Select.Item itemKey={2}>Option 2</Select.Item>
            </Select.Buttons>
          </Dialog.Frame>
        </Triggers.Provider>,
      );
      act(() => {
        fireEvent.keyDown(window, { code: "ArrowDown" });
        fireEvent.keyDown(window, { code: "Enter" });
      });
      return onChange;
    };

    it("should select with the keys in an open dialog", () => {
      expect(pressArrowDownEnter()).toHaveBeenCalled();
    });

    it("should ignore the keys when its triggers are disabled", () => {
      expect(pressArrowDownEnter(false)).not.toHaveBeenCalled();
    });
  });

  describe("disabled", () => {
    it("should ignore a click on a button", () => {
      const onChange = vi.fn();
      const c = render(
        <Select.Buttons value={1} onChange={onChange} disabled>
          <Select.Item itemKey={1}>Option 1</Select.Item>
          <Select.Item itemKey={2}>Option 2</Select.Item>
        </Select.Buttons>,
      );
      fireEvent.click(c.getByText("Option 2"));
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should ignore the keys", () => {
      const onChange = vi.fn();
      render(
        <Triggers.Provider>
          <Dialog.Frame visible>
            <Select.Buttons value={undefined} onChange={onChange} allowNone disabled>
              <Select.Item itemKey={1}>Option 1</Select.Item>
              <Select.Item itemKey={2}>Option 2</Select.Item>
            </Select.Buttons>
          </Dialog.Frame>
        </Triggers.Provider>,
      );
      act(() => {
        fireEvent.keyDown(window, { code: "ArrowDown" });
        fireEvent.keyDown(window, { code: "Enter" });
      });
      expect(onChange).not.toHaveBeenCalled();
    });
  });

  describe("preview", () => {
    const renderButtons = (preview?: boolean, onChange = vi.fn()) =>
      render(
        <Select.Buttons value={1} onChange={onChange} preview={preview}>
          <Select.Item itemKey={1}>Option 1</Select.Item>
          <Select.Item itemKey={2}>Option 2</Select.Item>
        </Select.Buttons>,
      );

    it("should render only the selected option as a preview", () => {
      const c = renderButtons(true);
      expect(c.getByText("Option 1").closest("button")?.classList).toContain(
        "lyra-btn--preview",
      );
      expect(c.queryByText("Option 2")).toBeNull();
    });

    it("should render None when nothing is selected", () => {
      const c = render(
        <Select.Buttons value={undefined} onChange={vi.fn()} preview>
          <Select.Item itemKey={1}>Option 1</Select.Item>
          <Select.Item itemKey={2}>Option 2</Select.Item>
        </Select.Buttons>,
      );
      expect(c.getByText("None")).toBeTruthy();
      expect(c.queryByText("Option 1")).toBeNull();
    });

    it("should not mark any button when preview is unset", () => {
      const c = renderButtons();
      expect(c.getByText("Option 1").closest("button")?.classList).not.toContain(
        "lyra-btn--preview",
      );
    });

    it("should swallow clicks while previewing", () => {
      const onChange = vi.fn();
      const c = renderButtons(true, onChange);
      fireEvent.click(c.getByText("Option 1"));
      expect(onChange).not.toHaveBeenCalled();
    });
  });
});

// Arrow keys walk the `keys` array, so buttons that drift out of that order break
// navigation with nothing on screen to show it.
describe("picker button order", () => {
  const ids = (c: RenderResult): string[] =>
    Array.from(c.container.querySelectorAll("button")).map((b) => b.id);

  it("should render text levels from XS to XL", () =>
    expect(ids(render(<Select.Text.Level value="h4" onChange={vi.fn()} />))).toEqual([
      "small",
      "h5",
      "h4",
      "h3",
      "h2",
    ]));

  it("should render component sizes from XS to XL", () =>
    expect(
      ids(render(<Select.Component.Size value="medium" onChange={vi.fn()} />)),
    ).toEqual(["tiny", "small", "medium", "large", "huge"]));

  it("should render text weights from light to bold", () =>
    expect(ids(render(<Select.Text.Weight value={400} onChange={vi.fn()} />))).toEqual([
      "250",
      "400",
      "500",
      "600",
    ]));

  it("should render alignments from start to end", () =>
    expect(
      ids(render(<Select.Flex.Alignment value="center" onChange={vi.fn()} />)),
    ).toEqual(["start", "center", "end"]));
});

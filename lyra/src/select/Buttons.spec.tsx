// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { Dialog } from "@/dialog";
import { List } from "@/list";
import { Menu } from "@/menu";
import { Select } from "@/select";

const renderButtons = (
  props: Partial<Select.ButtonsProps<number>> = {},
  count = 2,
): RenderResult =>
  render(
    <Select.Buttons value={1} onChange={vi.fn()} {...props}>
      {[1, 2, 3].slice(0, count).map((key) => (
        <Select.Item key={key} itemKey={key}>{`Option ${key}`}</Select.Item>
      ))}
    </Select.Buttons>,
  );

const classesOf = (c: RenderResult, text: string): DOMTokenList | undefined =>
  c.getByText(text).closest("button")?.classList;

const pressArrowDownEnter = (
  props: Partial<Select.ButtonsProps<number>> = {},
): ReturnType<typeof vi.fn> => {
  const onChange = vi.fn();
  render(
    <Dialog.Frame visible>
      <Select.Buttons value={undefined} onChange={onChange} allowNone {...props}>
        <Select.Item itemKey={1}>Option 1</Select.Item>
        <Select.Item itemKey={2}>Option 2</Select.Item>
      </Select.Buttons>
    </Dialog.Frame>,
  );
  act(() => {
    fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
    fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
  });
  return onChange;
};

interface ItemMenuProps {
  onKeys: (keys: string[]) => void;
}

// A selected list item that holds select buttons, inside a menu that acts on items.
const ItemMenu = ({ onKeys }: ItemMenuProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      {...menuProps}
      menu={({ keys }) => {
        onKeys(keys);
        return null;
      }}
    >
      <div onContextMenu={menuProps.open}>
        <List.Item itemKey="title" index={0} selected>
          <Select.Text.Weight value={600} onChange={vi.fn()} />
        </List.Item>
      </div>
    </Menu.ContextMenu>
  );
};

describe("Select.Item", () => {
  it.each(["Normal", "Bold"])(
    "should open the menu of the list item that holds it from the %s button",
    (name) => {
      const onKeys = vi.fn();
      const c = render(<ItemMenu onKeys={onKeys} />);
      fireEvent.contextMenu(c.getByRole("button", { name }));
      expect(onKeys).toHaveBeenLastCalledWith(["title"]);
    },
  );

  it("should render a collection of buttons", () => {
    const onChange = vi.fn();
    const c = renderButtons({ onChange }, 3);
    expect(c.getByText("Option 1")).toBeTruthy();
    expect(c.getByText("Option 2")).toBeTruthy();
    expect(c.getByText("Option 3")).toBeTruthy();
  });

  it("should mark the selected button with the selected class", () => {
    const c = renderButtons({}, 3);
    expect(classesOf(c, "Option 1")).toContain("lyra--selected");
    expect(classesOf(c, "Option 2")).not.toContain("lyra--selected");
    expect(classesOf(c, "Option 3")).not.toContain("lyra--selected");
  });

  it("should select no button for a required selection with no value", () => {
    const onChange = vi.fn<(next: number) => void>();
    const c = renderButtons({ value: undefined, onChange });
    const buttons = c.getAllByRole("button");
    for (const b of buttons) expect(b.classList).not.toContain("lyra--selected");
    fireEvent.click(c.getByText("Option 2"));
    expect(onChange).toHaveBeenCalledExactlyOnceWith(2, { clicked: 2 });
  });

  it("should render spaced text buttons by default", () => {
    const c = renderButtons();
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--text");
    expect(group?.classList).not.toContain("lyra--pack");
    expect(classesOf(c, "Option 1")).toContain("lyra-btn--text");
    expect(classesOf(c, "Option 2")).toContain("lyra-btn--text");
  });

  it("should pack outlined buttons for the outlined variant", () => {
    const c = renderButtons({ variant: "outlined" });
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--outlined");
    expect(group?.classList).toContain("lyra--pack");
    expect(classesOf(c, "Option 1")).toContain("lyra-btn--outlined");
  });

  it("should space card buttons apart for the card variant", () => {
    const c = renderButtons({ variant: "card" });
    const group = c.getByText("Option 1").closest(".lyra-select-btns");
    expect(group?.classList).toContain("lyra-select-btns--card");
    expect(group?.classList).not.toContain("lyra--pack");
    expect(classesOf(c, "Option 2")).toContain("lyra-btn--card");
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
    expect(classesOf(c, "Option 2")).toContain("lyra--selected");
    expect(classesOf(c, "Option 1")).not.toContain("lyra--selected");
    expect(classesOf(c, "Option 3")).not.toContain("lyra--selected");
  });

  describe("keys", () => {
    it("should select with the keys in an open dialog", () => {
      expect(pressArrowDownEnter()).toHaveBeenCalled();
    });

    it("should ignore the keys when its triggers are disabled", () => {
      expect(pressArrowDownEnter({ keysActive: false })).not.toHaveBeenCalled();
    });
  });

  describe("selection props", () => {
    it("should select the first option when autoSelectOnNone is set", () => {
      const onChange = vi.fn();
      renderButtons({ value: undefined, onChange, autoSelectOnNone: true });
      expect(onChange).toHaveBeenCalledWith(1, { clicked: 1 });
    });

    it("should start the hover at initialHover", () => {
      const onChange = vi.fn();
      render(
        <Dialog.Frame visible>
          <Select.Buttons value={undefined} onChange={onChange} initialHover={1}>
            <Select.Item itemKey={1}>Option 1</Select.Item>
            <Select.Item itemKey={2}>Option 2</Select.Item>
          </Select.Buttons>
        </Dialog.Frame>,
      );
      act(() => {
        fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
      });
      expect(onChange).toHaveBeenCalledExactlyOnceWith(2, { clicked: 2 });
    });

    it("should call moveX with the hovered option on the right arrow key", () => {
      const moveX = vi.fn();
      renderButtons({ moveX, initialHover: 0, keysActive: true });
      act(() => {
        fireEvent.keyDown(window, { key: "ArrowRight", code: "ArrowRight" });
      });
      expect(moveX).toHaveBeenCalledExactlyOnceWith(1, "right");
    });

    it.each([
      { does: "keep the dialog open by default", closes: false },
      {
        does: "close the dialog with closeDialogOnSelect",
        closeDialogOnSelect: true,
        closes: true,
      },
    ])("should $does on a selection", ({ closeDialogOnSelect, closes }) => {
      const onVisibleChange = vi.fn();
      const c = render(
        <Dialog.Frame visible onVisibleChange={onVisibleChange}>
          <Select.Buttons
            value={1}
            onChange={vi.fn()}
            closeDialogOnSelect={closeDialogOnSelect}
          >
            <Select.Item itemKey={1}>Option 1</Select.Item>
            <Select.Item itemKey={2}>Option 2</Select.Item>
          </Select.Buttons>
        </Dialog.Frame>,
      );
      fireEvent.click(c.getByText("Option 2"));
      expect(onVisibleChange.mock.calls).toEqual(closes ? [[false]] : []);
    });
  });

  describe("disabled", () => {
    it("should ignore a click on a button", () => {
      const onChange = vi.fn();
      const c = renderButtons({ onChange, disabled: true });
      fireEvent.click(c.getByText("Option 2"));
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should ignore the keys", () => {
      expect(pressArrowDownEnter({ disabled: true })).not.toHaveBeenCalled();
    });
  });

  describe("preview", () => {
    it("should render only the selected option as a preview", () => {
      const c = renderButtons({ preview: true });
      expect(classesOf(c, "Option 1")).toContain("lyra-btn--preview");
      expect(c.queryByText("Option 2")).toBeNull();
    });

    it("should render None when nothing is selected", () => {
      const c = renderButtons({ value: undefined, preview: true });
      expect(c.getByText("None")).toBeTruthy();
      expect(c.queryByText("Option 1")).toBeNull();
    });

    it("should not mark any button when preview is unset", () => {
      const c = renderButtons();
      expect(classesOf(c, "Option 1")).not.toContain("lyra-btn--preview");
    });

    it("should swallow clicks while previewing", () => {
      const onChange = vi.fn();
      const c = renderButtons({ preview: true, onChange });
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

  it("should show a weight that has no name as a selected button", () => {
    const c = render(<Select.Text.Weight value={700} onChange={vi.fn()} />);
    expect(ids(c)).toEqual(["250", "400", "500", "600", "700"]);
    expect(c.getByRole("button", { pressed: true }).textContent).toBe("700");
  });

  it("should draw each weight button in the size it takes", () => {
    const sizes = (size?: "small"): boolean[] => {
      const c = render(
        <Select.Text.Weight value={700} size={size} onChange={vi.fn()} />,
      );
      const small = c
        .getAllByRole("button")
        .map((b) => b.classList.contains("lyra--height-small"));
      c.unmount();
      return small;
    };
    expect(sizes("small")).toEqual([true, true, true, true, true]);
    expect(sizes()).toEqual([false, false, false, false, false]);
  });

  it.each([
    [400, "Normal"],
    [600, "Bold"],
    [700, "700"],
  ])("should name the weight %i %s", (weight, name) =>
    expect(Select.Text.weightName(weight)).toBe(name),
  );

  it("should render alignments from start to end", () =>
    expect(
      ids(render(<Select.Flex.Alignment value="center" onChange={vi.fn()} />)),
    ).toEqual(["start", "center", "end"]));
});

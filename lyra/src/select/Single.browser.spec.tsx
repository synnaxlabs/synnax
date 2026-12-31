// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  fireEvent,
  render,
  type RenderResult,
  screen,
} from "@testing-library/react";
import {
  type CSSProperties,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { Dialog } from "@/dialog";
import { Haul } from "@/haul";
import { Icon } from "@/icon";
import { Input } from "@/input";
import { List } from "@/list";
import { Menu } from "@/menu";
import { Select } from "@/select";
import { renderTestItem, TEST_DATA, type TestEntry } from "@/select/testutil";
import { Shortcut } from "@/shortcut";
import { dropHighlight, renderThemed } from "@/styletest";
import { mockGeometry } from "@/testutil";

// Shortcut closes the dialog and menu on Escape.
const Providers = ({ children }: PropsWithChildren): ReactElement => (
  <Shortcut.Provider>{children}</Shortcut.Provider>
);

describe("Select.Single", () => {
  beforeAll(() => mockGeometry(100, 100));

  const createSelectSingle = (
    initialValue?: string,
    /** Replaces the keys of the data, as a list that has not loaded every page. */
    initialKeys?: string[],
  ) => {
    const onChange = vi.fn();
    const SelectSingle = ({
      dataKeys = initialKeys,
      ...props
    }: Omit<
      Select.SingleProps<string, TestEntry>,
      "data" | "value" | "onChange" | "children" | "resourceName"
    > & { dataKeys?: string[] }) => {
      const { data, getItem, search } = List.useStaticData<string, TestEntry>({
        data: TEST_DATA,
      });
      const [value, setValue] = useState<string | undefined>(initialValue);
      const handleChange = (key: string | undefined) => {
        setValue(key);
        onChange(key);
      };
      return (
        <Select.Single<string, TestEntry>
          getItem={getItem}
          data={dataKeys ?? data}
          value={value}
          onChange={handleChange}
          resourceName="Test Item"
          onSearch={search}
          {...props}
        >
          {renderTestItem}
        </Select.Single>
      );
    };
    return {
      SelectSingle,
      onChange,
    };
  };

  it("should render a selection trigger", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    expect(c.getByText("Test Item")).toBeTruthy();
  });

  it("should name its dialog and its list after the trigger", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle initialVisible />);
    const name = "Options for Test Item";
    expect(c.getByRole("dialog", { name })).toBeTruthy();
    expect(c.getByRole("listbox", { name })).toBeTruthy();
  });

  it("should select the first entry when autoSelectOnNone is set", () => {
    const { SelectSingle, onChange } = createSelectSingle();
    render(<SelectSingle autoSelectOnNone virtual={false} />);
    expect(onChange).toHaveBeenCalledWith("1");
  });

  it("should close the selection dialog on one Escape from the search field", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />, { wrapper: Providers });
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.keyDown(c.getByRole("textbox"), { key: "Escape", code: "Escape" });
    expect(c.queryByRole("option", { name: "First Item Option" })).toBeNull();
  });

  it("should open the selection dialog when the trigger is clicked", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    expect(c.getByRole("option", { name: "First Item Option" })).toBeTruthy();
    expect(c.getByRole("option", { name: "Second Item Option" })).toBeTruthy();
    expect(c.getByRole("option", { name: "Third Item Option" })).toBeTruthy();
  });

  it("should close the selection dialog when the user clicks on the trigger", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("Test Item"));
    expect(c.queryByText("First Item Option")).toBeNull();
  });

  it("should call onChange when an item is selected", () => {
    const { SelectSingle, onChange } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(onChange).toHaveBeenCalledWith("1");
  });

  it("should close the dialog when an item is selected", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(c.queryByText("First Item Option")).toBeNull();
    expect(c.queryByText("Second Item Option")).toBeNull();
    expect(c.queryByText("Third Item Option")).toBeNull();
  });

  it("should display the selected item name in the trigger", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(c.getByRole("button", { name: "Test Item First Item" }).textContent).toBe(
      "First Item",
    );
  });

  it("should name the selected item with getName", () => {
    const { SelectSingle } = createSelectSingle("1");
    const c = render(
      <SelectSingle
        allowNone
        triggerProps={{ getName: (e) => `The ${(e as TestEntry).name}` }}
      />,
    );
    expect(c.getByText("The First Item")).toBeTruthy();
    expect(
      c.container.querySelector('[aria-label="Clear The First Item"]'),
    ).toBeTruthy();
  });

  it("should allow the user to change selection", () => {
    const { SelectSingle, onChange } = createSelectSingle();
    const c = render(<SelectSingle />);

    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(onChange).toHaveBeenCalledWith("1");

    fireEvent.click(c.getByText("First Item"));
    fireEvent.click(c.getByText("Second Item Option"));
    expect(onChange).toHaveBeenCalledWith("2");
    expect(c.getByText("Second Item")).toBeTruthy();
    expect(c.queryByText("First Item")).toBeNull();
  });

  it("should keep the selection when the user picks it again with allowNone", () => {
    const { SelectSingle, onChange } = createSelectSingle();
    const c = render(<SelectSingle allowNone />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));

    fireEvent.click(c.getByText("First Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(c.getByText("First Item")).toBeTruthy();
  });

  it("should not allow the user to deselect when allowNone is false", () => {
    const { SelectSingle, onChange } = createSelectSingle();
    const c = render(<SelectSingle allowNone={false} />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));

    fireEvent.click(c.getByText("First Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(onChange).toHaveBeenLastCalledWith("1");
    expect(c.getByText("First Item")).toBeTruthy();
  });

  it("should allow the caller to search for an item", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.change(c.getByPlaceholderText("Search Test Items..."), {
      target: { value: "First" },
    });
    expect(c.getByText("First Item Option")).toBeTruthy();
    expect(c.queryByText("Second Item Option")).toBeNull();
    expect(c.queryByText("Third Item Option")).toBeNull();
  });

  describe("highlight and search", () => {
    const openSelect = (props: { initialHover?: number } = {}, dataKeys?: string[]) => {
      const { SelectSingle, onChange } = createSelectSingle();
      const Component = ({ keys }: { keys?: string[] }) => (
        <SelectSingle virtual={false} {...props} dataKeys={keys} />
      );
      const c = render(<Component keys={dataKeys} />);
      fireEvent.click(c.getByText("Test Item"));
      const field = c.getByPlaceholderText("Search Test Items...");
      return {
        onChange,
        type: (value: string) => fireEvent.change(field, { target: { value } }),
        press: (key: string) => {
          fireEvent.keyDown(field, { key });
          fireEvent.keyUp(field, { key });
        },
        load: (keys: string[]) => c.rerender(<Component keys={keys} />),
      };
    };

    describe("Enter before the options answer the text", () => {
      const onCreate = vi.fn();
      const footer = (
        <Select.Item itemKey="create" onClick={onCreate}>
          Create
        </Select.Item>
      );
      const enterEarly = () => {
        onCreate.mockClear();
        const { SelectSingle, onChange } = createSelectSingle();
        const show = (searchVariant: Select.SearchVariant, dataKeys: string[]) => (
          <SelectSingle
            virtual={false}
            initialHover={0}
            searchVariant={searchVariant}
            dataKeys={dataKeys}
            footer={footer}
          />
        );
        const c = render(show("success", ["1", "2"]), { wrapper: Providers });
        fireEvent.click(c.getByText("Test Item"));
        const field = c.getByPlaceholderText("Search Test Items...");
        const type = (value: string) => fireEvent.change(field, { target: { value } });
        const press = (key: string) => {
          fireEvent.keyDown(field, { key, code: key });
          fireEvent.keyUp(field, { key, code: key });
        };
        type("Item");
        c.rerender(show("loading", ["1", "2"]));
        press("Enter");
        expect(onChange).not.toHaveBeenCalled();
        const answer = (keys: string[]) => c.rerender(show("success", keys));
        const fail = () => c.rerender(show("error", ["1", "2"]));
        return { onChange, type, press, answer, fail };
      };

      it("should pick the first match once it arrives", () => {
        const { onChange, press, answer } = enterEarly();
        press("Enter");
        answer(["3", "1"]);
        expect(onChange).toHaveBeenCalledExactlyOnceWith("3");
      });

      it("should click a footer option when nothing matches", () => {
        const { answer } = enterEarly();
        answer([]);
        expect(onCreate).toHaveBeenCalledOnce();
      });

      it.each(["ArrowDown", "Escape"])("should pick nothing after %s", (key) => {
        const { onChange, press, answer } = enterEarly();
        press(key);
        answer(["3"]);
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should pick nothing after the text changes", () => {
        const { onChange, type, answer } = enterEarly();
        type("Item O");
        answer(["3"]);
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should pick nothing when an answer comes after a failure", () => {
        const { onChange, answer, fail } = enterEarly();
        fail();
        answer(["3"]);
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should give the keys back when the search fails", () => {
        const { onChange, press, fail } = enterEarly();
        fail();
        press("ArrowDown");
        press("Enter");
        expect(onChange).toHaveBeenCalledExactlyOnceWith("2");
      });

      it("should pick only the option that the pointer picks", () => {
        const { onChange, answer } = enterEarly();
        fireEvent.click(screen.getByText("Second Item Option"));
        answer(["3"]);
        expect(onChange).toHaveBeenCalledExactlyOnceWith("2");
      });
    });

    it("should pick the first match of a text typed after the arrow keys", () => {
      const { onChange, type, press } = openSelect({ initialHover: 0 });
      press("ArrowDown");
      press("ArrowDown");
      type("Item");
      press("Enter");
      expect(onChange).toHaveBeenCalledExactlyOnceWith("1");
    });

    it("should pick nothing after typing when no option starts highlighted", () => {
      const { onChange, type, press } = openSelect();
      press("ArrowDown");
      press("ArrowDown");
      type("Item");
      press("Enter");
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should not go back to the old highlight with the old text", () => {
      const { onChange, type, press } = openSelect();
      press("ArrowDown");
      type("I");
      type("");
      press("Enter");
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should keep the highlight when the options change under one text", () => {
      const { onChange, type, press, load } = openSelect({ initialHover: 0 }, [
        "1",
        "2",
      ]);
      type("Item");
      press("ArrowDown");
      load(["3", "1", "2"]);
      press("Enter");
      expect(onChange).toHaveBeenCalledExactlyOnceWith("2");
    });

    it("should pick no old option while the matches load", () => {
      const { onChange, type, press, load } = openSelect({}, ["1", "2"]);
      press("ArrowDown");
      type("Third");
      press("Enter");
      load(["3"]);
      press("Enter");
      expect(onChange).not.toHaveBeenCalled();
      press("ArrowDown");
      press("Enter");
      expect(onChange).toHaveBeenCalledExactlyOnceWith("3");
    });
  });

  it("should show every item again after a search and a close", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.change(c.getByPlaceholderText("Search Test Items..."), {
      target: { value: "First" },
    });
    fireEvent.click(c.getByText("First Item Option"));
    fireEvent.click(c.getByText("First Item"));
    expect(c.getByText("Second Item Option")).toBeTruthy();
    expect(c.getByText("Third Item Option")).toBeTruthy();
  });

  it("should work with initial value", () => {
    const onChange = vi.fn();
    const SelectSingle = () => {
      const { data, getItem, search } = List.useStaticData<string, TestEntry>({
        data: TEST_DATA,
      });
      return (
        <Select.Single<string, TestEntry>
          getItem={getItem}
          data={data}
          value="2"
          onChange={onChange}
          resourceName="Test Item"
          onSearch={search}
        >
          {renderTestItem}
        </Select.Single>
      );
    };
    const c = render(<SelectSingle />);
    expect(c.getByRole("button", { name: "Test Item Second Item" }).textContent).toBe(
      "Second Item",
    );
  });

  it("should name the trigger by its resource", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle />);
    expect(c.getByRole("button", { name: "Test Item" })).toBeTruthy();
  });

  it("should prompt a selection when a visible label names the field", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(
      <Input.Item label="Item">
        <SelectSingle />
      </Input.Item>,
    );
    expect(c.getByText("Select Test Item")).toBeTruthy();
  });

  it("should make the selected item inert when a re-select changes nothing", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle allowNone={false} closeDialogOnSelect={false} />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(c.getByRole("option", { name: "First Item Option" }).classList).toContain(
      "lyra-btn--prevent-click",
    );
  });

  it("should call onReselect and not onChange when the user picks the selected item", () => {
    const onReselect = vi.fn();
    const { SelectSingle, onChange } = createSelectSingle("1");
    const c = render(
      <SelectSingle
        allowNone={false}
        closeDialogOnSelect={false}
        onReselect={onReselect}
      />,
    );
    fireEvent.click(c.getByText("First Item"));
    fireEvent.click(c.getByText("First Item Option"));
    expect(onReselect).toHaveBeenCalledExactlyOnceWith("1");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should keep the selected item clickable when a re-select closes", () => {
    const { SelectSingle } = createSelectSingle();
    const c = render(<SelectSingle allowNone={false} />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("First Item Option"));
    fireEvent.click(c.getByText("First Item"));
    expect(
      c.getByRole("option", { name: "First Item Option" }).classList,
    ).not.toContain("lyra-btn--prevent-click");
  });

  describe("selected first", () => {
    const options = (c: RenderResult): string[] =>
      c.getAllByRole("option").map((option) => option.textContent ?? "");
    const toggle = (c: RenderResult): void => {
      fireEvent.click(c.getByRole("button", { name: /^Test Item/ }));
    };

    it("should list the selected item first when the dialog opens", () => {
      const { SelectSingle } = createSelectSingle("3");
      const c = render(<SelectSingle />);
      toggle(c);
      expect(options(c)).toEqual([
        "Third Item Option",
        "First Item Option",
        "Second Item Option",
      ]);
    });

    it("should keep the order while the dialog stays open", () => {
      const { SelectSingle, onChange } = createSelectSingle("3");
      const c = render(<SelectSingle closeDialogOnSelect={false} />);
      toggle(c);
      fireEvent.click(c.getByText("Second Item Option"));
      expect(onChange).toHaveBeenLastCalledWith("2");
      expect(options(c)).toEqual([
        "Third Item Option",
        "First Item Option",
        "Second Item Option",
      ]);
    });

    it("should list the new selection first when the dialog opens again", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle />);
      toggle(c);
      fireEvent.click(c.getByText("Second Item Option"));
      toggle(c);
      expect(options(c)).toEqual([
        "Second Item Option",
        "First Item Option",
        "Third Item Option",
      ]);
    });

    it("should list the matches of a search in their own order", () => {
      const { SelectSingle } = createSelectSingle("3");
      const c = render(<SelectSingle />);
      toggle(c);
      const search = c.getByPlaceholderText("Search Test Items...");
      fireEvent.change(search, { target: { value: "Item" } });
      expect(options(c)).toEqual([
        "First Item Option",
        "Second Item Option",
        "Third Item Option",
      ]);
      fireEvent.change(search, { target: { value: "" } });
      expect(options(c)).toEqual([
        "Third Item Option",
        "First Item Option",
        "Second Item Option",
      ]);
    });

    it("should leave out a selected key that names no item", () => {
      const { SelectSingle } = createSelectSingle("deleted");
      const c = render(<SelectSingle />);
      toggle(c);
      expect(options(c)).toEqual([
        "First Item Option",
        "Second Item Option",
        "Third Item Option",
      ]);
    });

    it("should list a selected item that the data has not loaded", () => {
      const { SelectSingle } = createSelectSingle("3", ["1", "2"]);
      const c = render(<SelectSingle />);
      toggle(c);
      expect(options(c)).toEqual([
        "Third Item Option",
        "First Item Option",
        "Second Item Option",
      ]);
    });
  });

  describe("narrow layout", () => {
    const select = (c: ReturnType<typeof render>): HTMLElement => {
      fireEvent.click(c.getByText("Test Item"));
      fireEvent.click(c.getByText("First Item Option"));
      return c.getByRole("button", { name: "Test Item First Item" });
    };

    const hoverPastDelay = (el: HTMLElement): void => {
      vi.useFakeTimers();
      fireEvent.pointerOver(el, { pointerType: "mouse" });
      act(() => {
        vi.advanceTimersByTime(2000);
      });
      vi.useRealTimers();
    };

    const getTooltip = (): HTMLElement | null =>
      document.querySelector<HTMLElement>(".lyra-tooltip");

    it("should show the selected name in a label that fades on overflow", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle />);
      select(c);
      const label = c.getByText("First Item");
      expect(label.classList).toContain("lyra-select__label");
      expect(label.classList).toContain("lyra-text--overflow-fade");
    });

    it("should mark a collapsible trigger", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ collapsible: true }} />);
      expect(c.getByRole("button", { name: "Test Item" }).classList).toContain(
        "lyra-select-single-trigger--collapsible",
      );
    });

    it("should show the name in a tooltip once the collapsed trigger hides it", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ collapsible: true }} />);
      const trigger = select(c);
      c.getByText("First Item").style.display = "none";
      hoverPastDelay(trigger);
      expect(getTooltip()?.textContent).toBe("First Item");
    });

    it("should not show the name tooltip while the name is readable", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ collapsible: true }} />);
      hoverPastDelay(select(c));
      expect(getTooltip()).toBeNull();
    });
  });

  describe("end content", () => {
    const renderEndContent = (entry: unknown) =>
      entry == null ? undefined : `${(entry as TestEntry).key} end`;

    const select = (c: ReturnType<typeof render>): void => {
      fireEvent.click(c.getByText("Test Item"));
      fireEvent.click(c.getByText("First Item Option"));
    };

    it("should render content from the selected entry before the caret", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ renderEndContent }} />);
      select(c);
      const end = c.getByText("1 end");
      expect(end.classList).toContain("lyra-select-single-trigger__end");
      expect(end.nextElementSibling?.classList).toContain("lyra-caret-animated");
    });

    it("should keep end content at its own width at the trailing edge by default", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ renderEndContent }} />);
      select(c);
      const endEl = c.getByText("1 end");
      const end = getComputedStyle(endEl);
      expect([end.flexGrow, end.flexShrink, end.contain]).toEqual(["0", "0", "none"]);
      const label = endEl.previousElementSibling as HTMLElement;
      expect(getComputedStyle(label).flexGrow).toEqual("1");
    });

    it("should give end content all the room that the name leaves through the end and label properties", () => {
      const { SelectSingle } = createSelectSingle();
      const style = {
        "--pluto-select-label-grow": "0",
        "--pluto-select-end-flex": "1 1 0",
        "--pluto-select-end-contain": "inline-size",
      } as CSSProperties;
      const c = render(<SelectSingle triggerProps={{ renderEndContent, style }} />);
      select(c);
      const endEl = c.getByText("1 end");
      const end = getComputedStyle(endEl);
      expect([end.flexGrow, end.flexShrink, end.flexBasis, end.contain]).toEqual([
        "1",
        "1",
        "0px",
        "inline-size",
      ]);
      const label = endEl.previousElementSibling as HTMLElement;
      expect(getComputedStyle(label).flexGrow).toEqual("0");
    });

    it("should render no end content without a selection", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle triggerProps={{ renderEndContent }} />);
      expect(c.container.querySelector(".lyra-select-single-trigger__end")).toBeNull();
    });

    it("should render no end content on an icon-only trigger", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(
        <SelectSingle
          icon={<Icon.Add />}
          triggerProps={{ renderEndContent, iconOnly: true }}
        />,
      );
      fireEvent.click(c.getByRole("button"));
      fireEvent.click(c.getByText("First Item Option"));
      expect(c.queryByText("1 end")).toBeNull();
    });
  });

  describe("clear", () => {
    const select = (c: ReturnType<typeof render>): void => {
      fireEvent.click(c.getByText("Test Item"));
      fireEvent.click(c.getByText("First Item Option"));
    };

    it("should clear the selection from the button on its icon", () => {
      const { SelectSingle, onChange } = createSelectSingle();
      const c = render(<SelectSingle allowNone icon={<Icon.Add />} />);
      select(c);
      fireEvent.click(c.getByLabelText("Clear First Item"));
      expect(onChange).toHaveBeenLastCalledWith(null);
      expect(c.getByText("Test Item")).toBeTruthy();
      expect(c.queryByLabelText("Clear First Item")).toBeNull();
    });

    it("should not open the dialog when the selection is cleared", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle allowNone icon={<Icon.Add />} />);
      select(c);
      fireEvent.click(c.getByLabelText("Clear First Item"));
      expect(c.queryByText("Second Item Option")).toBeNull();
    });

    it("should clear the selection with Delete on the focused trigger", () => {
      const { SelectSingle, onChange } = createSelectSingle();
      const c = render(<SelectSingle allowNone icon={<Icon.Add />} />);
      select(c);
      const trigger = c.getByText("First Item").closest("button");
      if (trigger == null) throw new Error("the trigger did not render");
      fireEvent.keyDown(trigger, { key: "Delete" });
      expect(onChange).toHaveBeenLastCalledWith(null);
    });

    interface StoredProps {
      value: string;
      onChange?: (key: string | null) => void;
    }

    // Holds a fixed value, which may have no entry in the data.
    const Stored = ({ value, onChange = vi.fn() }: StoredProps) => {
      const { data, getItem } = List.useStaticData<string, TestEntry>({
        data: TEST_DATA,
      });
      return (
        <Select.Single<string, TestEntry>
          resourceName="Test Item"
          data={data}
          getItem={getItem}
          value={value}
          onChange={onChange}
          allowNone
          icon={<Icon.Add />}
        >
          {renderTestItem}
        </Select.Single>
      );
    };

    it("should clear a selected key that has no entry", () => {
      const onChange = vi.fn();
      const c = render(<Stored value="missing" onChange={onChange} />);
      fireEvent.click(c.getByLabelText("Clear selection"));
      expect(onChange).toHaveBeenLastCalledWith(null, { clicked: null });
    });

    it("should not show the button for an empty key", () => {
      const c = render(<Stored value="" />);
      expect(c.queryByLabelText(/^Clear/)).toBeNull();
    });

    it("should not show the button when the select requires a selection", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle allowNone={false} icon={<Icon.Add />} />);
      select(c);
      expect(c.queryByLabelText("Clear First Item")).toBeNull();
    });

    it("should clear the selection from the button on its caret without an icon", () => {
      const { SelectSingle, onChange } = createSelectSingle();
      const c = render(<SelectSingle allowNone />);
      select(c);
      fireEvent.click(c.getByLabelText("Clear First Item"));
      expect(onChange).toHaveBeenLastCalledWith(null);
      expect(c.getByText("Test Item")).toBeTruthy();
    });

    it("should not show the button without an icon or a caret", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle allowNone triggerProps={{ hideCaret: true }} />);
      select(c);
      expect(c.queryByLabelText("Clear First Item")).toBeNull();
    });
  });

  describe("preview", () => {
    it("should mark the trigger as a preview", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle preview />);
      expect(c.getByText("None").closest("button")?.classList).toContain(
        "lyra-btn--preview",
      );
    });

    it("should render None instead of the placeholder while previewing", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle preview />);
      expect(c.queryByText("Test Item")).toBeNull();
      expect(c.getByText("None")).toBeTruthy();
    });

    it("should not open the dialog while previewing", () => {
      const { SelectSingle } = createSelectSingle();
      const c = render(<SelectSingle preview />);
      fireEvent.click(c.getByText("None"));
      expect(c.queryByText("First Item Option")).toBeNull();
    });
  });

  describe("drag", () => {
    const HAUL_TYPE = "test-item";
    const MIXED: Haul.Item[] = [
      { type: "foreign", key: "1" },
      { type: HAUL_TYPE, key: "3" },
    ];
    const refuseThird = ({ key }: Haul.Item): boolean => key !== "3";

    const MixedSource = () => {
      const { startDrag } = Haul.useDrag({ type: "foreign", key: "mixed" });
      return (
        <button
          aria-label="Mixed drag"
          onDragStart={(event) => startDrag({ event, items: MIXED, preview: null })}
        />
      );
    };

    const renderPair = async (
      singleProps: Partial<Select.SingleProps<string, TestEntry>> = {},
      multipleProps: Partial<Select.MultipleProps<string, TestEntry>> = {},
    ) => {
      const onSingleChange = vi.fn();
      const onMultipleChange = vi.fn();
      const Pair = () => {
        const { data, getItem } = List.useStaticData<string, TestEntry>({
          data: TEST_DATA,
        });
        return (
          <Haul.Provider>
            <Select.Single<string, TestEntry>
              getItem={getItem}
              data={data}
              value="2"
              onChange={onSingleChange}
              resourceName="Source"
              haulType={HAUL_TYPE}
              {...singleProps}
            >
              {renderTestItem}
            </Select.Single>
            <Select.Multiple<string, TestEntry>
              getItem={getItem}
              data={data}
              value={[]}
              onChange={onMultipleChange}
              resourceName="Target"
              haulType={HAUL_TYPE}
              {...multipleProps}
            >
              {renderTestItem}
            </Select.Multiple>
            <MixedSource />
          </Haul.Provider>
        );
      };
      await renderThemed(<Pair />);
      const source = screen.getByRole("button", { name: /^Source/ });
      const target = screen.getByRole("button", { name: "Targets" });
      const mixed = screen.getByRole("button", { name: "Mixed drag" });
      return { source, target, mixed, onSingleChange, onMultipleChange };
    };

    it("should copy the selection into a select it is dropped on", async () => {
      const { source, target, onSingleChange, onMultipleChange } = await renderPair();
      expect(source.draggable).toBe(true);
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      fireEvent.drop(target, { dataTransfer: new DataTransfer() });
      expect(onMultipleChange).toHaveBeenCalledWith(["2"], expect.anything());
      expect(onSingleChange).not.toHaveBeenCalled();
    });

    it("should drop only the entries of its own type on a single select", async () => {
      const { source, mixed, onSingleChange } = await renderPair();
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      fireEvent.drop(source, { dataTransfer: new DataTransfer() });
      expect(onSingleChange).toHaveBeenCalledExactlyOnceWith("3", expect.anything());
    });

    it("should select a dropped entry that is not already selected", async () => {
      const Source = () => {
        const { startDrag } = Haul.useDrag({ type: HAUL_TYPE, key: "pair" });
        return (
          <button
            aria-label="Pair drag"
            onDragStart={(event) =>
              startDrag({
                event,
                items: [
                  { type: HAUL_TYPE, key: "2" },
                  { type: HAUL_TYPE, key: "3" },
                ],
                preview: null,
              })
            }
          />
        );
      };
      const onChange = vi.fn();
      const Pair = () => {
        const { data, getItem } = List.useStaticData<string, TestEntry>({
          data: TEST_DATA,
        });
        return (
          <Haul.Provider>
            <Select.Single<string, TestEntry>
              getItem={getItem}
              data={data}
              value="2"
              onChange={onChange}
              resourceName="Source"
              haulType={HAUL_TYPE}
            >
              {renderTestItem}
            </Select.Single>
            <Source />
          </Haul.Provider>
        );
      };
      await renderThemed(<Pair />);
      const single = screen.getByRole("button", { name: /^Source/ });
      fireEvent.dragStart(screen.getByRole("button", { name: "Pair drag" }), {
        dataTransfer: new DataTransfer(),
      });
      expect(dropHighlight(single)).toBe("light");
      fireEvent.drop(single, { dataTransfer: new DataTransfer() });
      expect(onChange).toHaveBeenCalledExactlyOnceWith("3", expect.anything());
    });

    it("should drop only the entries of its own type on a multiple select", async () => {
      const { target, mixed, onMultipleChange } = await renderPair();
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      fireEvent.drop(target, { dataTransfer: new DataTransfer() });
      expect(onMultipleChange).toHaveBeenCalledExactlyOnceWith(
        ["3"],
        expect.anything(),
      );
    });

    it("should refuse a drag whose entries a single select's canDropItem refuses", async () => {
      const { source, target, mixed, onSingleChange } = await renderPair({
        triggerProps: { canDropItem: refuseThird },
      });
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(target)).toBe("light");
      expect(dropHighlight(source)).toBe("none");
      fireEvent.drop(source, { dataTransfer: new DataTransfer() });
      expect(onSingleChange).not.toHaveBeenCalled();
    });

    it("should refuse a drag whose entries a multiple select's canDropItem refuses", async () => {
      const { source, target, mixed, onMultipleChange } = await renderPair(
        {},
        { triggerProps: { canDropItem: refuseThird } },
      );
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(source)).toBe("light");
      expect(dropHighlight(target)).toBe("none");
      fireEvent.drop(target, { dataTransfer: new DataTransfer() });
      expect(onMultipleChange).not.toHaveBeenCalled();
    });

    // A right click must reach a read-only trigger, so a drag reaches it too.
    it("should refuse every drag while a select is read-only", async () => {
      const { source, target, mixed, onSingleChange, onMultipleChange } =
        await renderPair({ preview: true }, { preview: true, value: ["1"] });
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      for (const select of [source, target]) {
        expect(dropHighlight(select)).toBe("none");
        fireEvent.drop(select, { dataTransfer: new DataTransfer() });
      }
      expect(onSingleChange).not.toHaveBeenCalled();
      expect(onMultipleChange).not.toHaveBeenCalled();
    });

    it("should highlight a tag group that can take the drag, strongly under it", async () => {
      const { source, target } = await renderPair();
      expect(dropHighlight(target)).toBe("none");
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(target)).toBe("light");
      fireEvent.dragEnter(target, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(target)).toBe("strong");
    });

    it("should highlight a select trigger that can take the drag, strongly under it", async () => {
      const { source, mixed } = await renderPair();
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(source)).toBe("light");
      fireEvent.dragEnter(source, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(source)).toBe("strong");
    });

    it("should not highlight a select trigger for a drag of its own selection", async () => {
      const { source } = await renderPair();
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      fireEvent.dragEnter(source, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(source)).toBe("none");
    });

    it("should take only the drags that its trigger's canDrop accepts", async () => {
      const onDrop = vi.fn(({ items }: Haul.OnDropProps) => items);
      const { source, mixed } = await renderPair({
        triggerProps: { canDrop: () => false, onDrop },
      });
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      expect(dropHighlight(source)).toBe("none");
      fireEvent.drop(source, { dataTransfer: new DataTransfer() });
      expect(onDrop).not.toHaveBeenCalled();
    });

    it("should pass a drop to its trigger's onDrop", async () => {
      const onDrop = vi.fn(({ items }: Haul.OnDropProps) => items);
      const { source, mixed, onSingleChange } = await renderPair({
        triggerProps: { canDrop: () => true, onDrop },
      });
      fireEvent.dragStart(mixed, { dataTransfer: new DataTransfer() });
      fireEvent.drop(source, { dataTransfer: new DataTransfer() });
      expect(onDrop).toHaveBeenCalledOnce();
      expect(onSingleChange).not.toHaveBeenCalled();
    });

    it("should not be draggable while disabled", async () => {
      const { source } = await renderPair({ disabled: true });
      expect(source.draggable).toBe(false);
    });

    it("should picture the selection by its name", async () => {
      const { source } = await renderPair();
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      const layer = document.querySelector(".lyra-haul__layer");
      expect(layer?.textContent).toBe("Second Item");
    });

    it("should picture the selection with the preview that its trigger renders", async () => {
      const { source } = await renderPair({
        triggerProps: {
          renderHaulPreview: (entry) => `Custom ${(entry as TestEntry).name}`,
        },
      });
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      const layer = document.querySelector(".lyra-haul__layer");
      expect(layer?.textContent).toBe("Custom Second Item");
    });

    it("should not drag a selected key with no entry", async () => {
      const { source, target, onMultipleChange } = await renderPair({ value: "0" });
      expect(source.draggable).toBe(false);
      fireEvent.dragStart(source, { dataTransfer: new DataTransfer() });
      fireEvent.drop(target, { dataTransfer: new DataTransfer() });
      expect(onMultipleChange).not.toHaveBeenCalled();
    });
  });

  describe("option menu", () => {
    const menu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => (
      <Menu.Menu>
        <Menu.Item itemKey="edit">{`menu for ${keys.join(",")}`}</Menu.Item>
      </Menu.Menu>
    );

    const openDialog = (props: Partial<Select.SingleProps<string, TestEntry>> = {}) => {
      const { SelectSingle, onChange } = createSelectSingle();
      const c = render(<SelectSingle virtual={false} {...props} />, {
        wrapper: Providers,
      });
      fireEvent.click(c.getByText("Test Item"));
      return { c, onChange };
    };

    const SHIFT_F10 = { key: "F10", code: "F10", shiftKey: true };
    const MENU_KEY = { key: "ContextMenu", code: "ContextMenu" };

    it("should open the menu on a right click of an option, given its key", () => {
      const { c } = openDialog({ menu });
      const second = c.getByRole("option", { name: "Second Item Option" });
      expect(fireEvent.contextMenu(second)).toBe(false);
      expect(c.getByText("menu for 2")).toBeTruthy();
    });

    it("should open the menu of the hovered option on a press of Shift+F10", () => {
      const { c } = openDialog({ menu, initialHover: 1 });
      expect(fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10)).toBe(false);
      expect(c.getByText("menu for 2")).toBeTruthy();
    });

    it("should open the menu of the hovered option on a release of the Menu key", () => {
      const { c } = openDialog({ menu, initialHover: 1 });
      expect(fireEvent.keyDown(c.getByRole("textbox"), MENU_KEY)).toBe(false);
      expect(c.queryByRole("menu")).toBeNull();
      fireEvent.keyUp(c.getByRole("textbox"), MENU_KEY);
      expect(c.getByText("menu for 2")).toBeTruthy();
    });

    it("should leave the menu keys to the platform while no option holds the hover", () => {
      const { c } = openDialog({ menu });
      expect(fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10)).toBe(true);
      expect(c.queryByRole("menu")).toBeNull();
    });

    it("should leave a right click and the menu keys to the platform without a menu", () => {
      const { c } = openDialog({ initialHover: 1 });
      const second = c.getByRole("option", { name: "Second Item Option" });
      expect(fireEvent.contextMenu(second)).toBe(true);
      expect(fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10)).toBe(true);
      expect(c.queryByRole("menu")).toBeNull();
    });

    it("should open the menu of a fixed option on Shift+F10 and a right click", () => {
      const { c } = openDialog({
        menu,
        initialHover: 0,
        fixedItems: <Select.Item<string> itemKey="pinned">Pinned</Select.Item>,
      });
      expect(fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10)).toBe(false);
      expect(c.getByText("menu for pinned")).toBeTruthy();
      fireEvent.click(c.getByText("menu for pinned"));
      expect(c.queryByRole("menu")).toBeNull();
      expect(fireEvent.contextMenu(c.getByRole("option", { name: "Pinned" }))).toBe(
        false,
      );
      expect(c.getByText("menu for pinned")).toBeTruthy();
    });

    it("should leave a pinned option to the platform", () => {
      const { c } = openDialog({
        menu,
        initialHover: 3,
        footer: <Select.Item<string> itemKey="pinned">Pinned</Select.Item>,
      });
      const pinned = c.getByRole("option", { name: "Pinned" });
      expect(fireEvent.contextMenu(pinned)).toBe(true);
      expect(fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10)).toBe(true);
      expect(c.queryByRole("menu")).toBeNull();
    });

    it("should leave an option that hasMenu refuses to the platform", () => {
      const { c } = openDialog({
        menu,
        hasMenu: (key) => key !== "2",
        initialHover: 1,
      });
      const textbox = c.getByRole("textbox");
      const second = c.getByRole("option", { name: "Second Item Option" });
      expect(fireEvent.contextMenu(second)).toBe(true);
      expect(fireEvent.keyDown(textbox, SHIFT_F10)).toBe(true);
      expect(fireEvent.keyDown(textbox, MENU_KEY)).toBe(true);
      expect(fireEvent.keyUp(textbox, MENU_KEY)).toBe(true);
      expect(c.queryByRole("menu")).toBeNull();
      const first = c.getByRole("option", { name: "First Item Option" });
      expect(fireEvent.contextMenu(first)).toBe(false);
      expect(c.getByText("menu for 1")).toBeTruthy();
    });

    it("should not move the hover on an arrow key in the open menu", () => {
      const { c, onChange } = openDialog({ menu, initialHover: 1 });
      fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10);
      fireEvent.keyDown(c.getByRole("menu"), { key: "ArrowDown", code: "ArrowDown" });
      fireEvent.keyDown(c.getByRole("menu"), { key: "Escape", code: "Escape" });
      fireEvent.keyDown(c.getByRole("textbox"), { key: "Enter", code: "Enter" });
      expect(onChange).toHaveBeenCalledExactlyOnceWith("2");
    });

    it("should close only the menu on Escape in the open menu", () => {
      const { c } = openDialog({ menu, initialHover: 1 });
      fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10);
      fireEvent.keyDown(c.getByRole("menu"), { key: "Escape", code: "Escape" });
      expect(c.queryByRole("menu")).toBeNull();
      expect(c.getByRole("option", { name: "Second Item Option" })).toBeTruthy();
    });

    it("should keep the dialog open when a menu item is clicked", () => {
      const { c } = openDialog({ menu, initialHover: 1 });
      fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10);
      fireEvent.click(c.getByText("menu for 2"));
      expect(c.queryByRole("menu")).toBeNull();
      expect(c.getByRole("option", { name: "Second Item Option" })).toBeTruthy();
    });

    it("should let a menu item open a view in place of the options", () => {
      const ViewMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
        const { open } = Dialog.useViews();
        return (
          <Menu.Menu onChange={() => open("Edit", <span>{`editing ${keys[0]}`}</span>)}>
            <Menu.Item itemKey="edit">Edit</Menu.Item>
          </Menu.Menu>
        );
      };
      const { c } = openDialog({ menu: (props) => <ViewMenu {...props} /> });
      fireEvent.contextMenu(c.getByRole("option", { name: "Second Item Option" }));
      fireEvent.click(c.getByText("Edit"));
      expect(c.getByText("editing 2")).toBeTruthy();
    });

    it("should open no menu while a view shows", () => {
      const ViewMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
        const { open } = Dialog.useViews();
        return (
          <Menu.Menu onChange={() => open("Edit", <span>{`editing ${keys[0]}`}</span>)}>
            <Menu.Item itemKey="edit">Edit</Menu.Item>
          </Menu.Menu>
        );
      };
      const { c } = openDialog({
        menu: (props) => <ViewMenu {...props} />,
        initialHover: 1,
      });
      fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10);
      fireEvent.click(c.getByText("Edit"));
      const view = c.getByText("editing 2");
      expect(fireEvent.keyDown(view, SHIFT_F10)).toBe(true);
      const second = c.getByRole("option", {
        name: "Second Item Option",
        hidden: true,
      });
      expect(fireEvent.contextMenu(second)).toBe(true);
      expect(c.queryByRole("menu")).toBeNull();
    });

    it("should not select the hovered option on Enter in the open menu", () => {
      const { c, onChange } = openDialog({ menu, initialHover: 1 });
      fireEvent.keyDown(c.getByRole("textbox"), SHIFT_F10);
      fireEvent.keyDown(c.getByRole("menu"), { key: "Enter", code: "Enter" });
      expect(onChange).not.toHaveBeenCalled();
    });
  });
});

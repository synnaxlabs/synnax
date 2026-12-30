// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";
import { renderToString } from "react-dom/server";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { Icon } from "@/icon";
import type { Input } from "@/input";
import { List } from "@/list";
import { Select } from "@/select";
import { disableActEnvironment, mockBoundingClientRect } from "@/testutil";

const Fixed = ({ initialVisible }: { initialVisible?: boolean }) => (
  <Select.Simple<string>
    value="1"
    onChange={vi.fn()}
    resourceName="Test Item"
    initialVisible={initialVisible}
  >
    <Select.Item itemKey="1">First Item</Select.Item>
    <Select.Item itemKey="2">Second Item</Select.Item>
  </Select.Simple>
);

describe("Select.Simple", () => {
  beforeAll(() => {
    Element.prototype.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
  });
  const onChange = vi.fn();
  const SelectSimple = () => {
    const [value, setValue] = useState("");
    const handleChange = (key: string) => {
      setValue(key);
      onChange(key);
    };
    return (
      <Select.Simple<string>
        value={value}
        onChange={handleChange}
        resourceName="Test Item"
      >
        <Select.Item itemKey="1">First Item</Select.Item>
        <Select.Item itemKey="2">
          <Icon.Add />
          Second Item
        </Select.Item>
        <Select.Item itemKey="3">Third Item</Select.Item>
        <Select.Item itemKey="4">Another Item</Select.Item>
      </Select.Simple>
    );
  };

  it("should render a selection trigger", () => {
    const c = render(<SelectSimple />);
    expect(c.getByText("Test Item")).toBeTruthy();
  });

  it("should open the selection dialog when the trigger is clicked", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    expect(c.getByText("First Item")).toBeTruthy();
    expect(c.getByText("Second Item")).toBeTruthy();
  });

  it("should call onChange when an item is selected and the dialog is closed", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("Second Item"));
    expect(onChange).toHaveBeenCalledWith("2");
  });

  describe("accessible names", () => {
    const names = (c: RenderResult): (string | null)[] =>
      [c.getByRole("dialog"), c.getByRole("listbox")].map((el) =>
        el.getAttribute("aria-label"),
      );
    const props = { onChange: vi.fn(), resourceName: "mode", initialVisible: true };
    const options = <Select.Item itemKey="fast">Fast</Select.Item>;

    it("should name the dialog and the list after the trigger", () => {
      const c = render(
        <Select.Simple<string> {...props} value="fast">
          {options}
        </Select.Simple>,
      );
      expect(names(c)).toEqual(["Options for Mode", "Options for Mode"]);
    });

    it("should name them after the plural when it selects many options", () => {
      const c = render(
        <Select.Simple<string> {...props} multiple value={["fast"]}>
          {options}
        </Select.Simple>,
      );
      expect(names(c)).toEqual(["Options for Modes", "Options for Modes"]);
    });

    it("should name them after a trigger with its own name", () => {
      const c = render(
        <Select.Simple<string>
          {...props}
          value="fast"
          triggerProps={{ "aria-label": "Pump mode" }}
        >
          {options}
        </Select.Simple>,
      );
      expect(names(c)).toEqual(["Options for Pump mode", "Options for Pump mode"]);
    });

    it("should leave the name of the trigger to the trigger alone", () => {
      const c = render(
        <Select.Simple<string> {...props} value="fast">
          {options}
        </Select.Simple>,
      );
      expect(c.getAllByLabelText("Mode")).toEqual([
        c.getByRole("button", { name: "Mode Fast" }),
      ]);
    });

    it("should take a name given to the dialog", () => {
      const c = render(
        <Select.Simple<string>
          {...props}
          value="fast"
          dialogProps={{ "aria-label": "Speeds" }}
        >
          {options}
        </Select.Simple>,
      );
      expect(names(c)).toEqual(["Speeds", "Speeds"]);
    });
  });

  it("should render a search box", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    expect(c.getByPlaceholderText("Search Test Items...")).toBeTruthy();
  });

  it("should leave out the search box when the search is hidden", () => {
    const c = render(
      <Select.Simple<string>
        value=""
        onChange={vi.fn()}
        resourceName="Level"
        searchHidden
      >
        <Select.Item itemKey="low">Low</Select.Item>
        <Select.Item itemKey="high">High</Select.Item>
      </Select.Simple>,
    );
    fireEvent.click(c.getByText("Level"));
    expect(c.getByText("High")).toBeTruthy();
    expect(c.queryByPlaceholderText("Search levels...")).toBeNull();
  });

  describe("footer", () => {
    const renderFooter = (onChange = vi.fn()) =>
      render(
        <Select.Simple<string>
          value=""
          onChange={onChange}
          resourceName="Mode"
          footer={<Select.Item itemKey="auto">Auto mode</Select.Item>}
        >
          <Select.Item itemKey="sm">Frame sync</Select.Item>
          <Select.Item itemKey="dc">Clock sync</Select.Item>
        </Select.Simple>,
      );

    it("should pin the footer outside the scrolling list", () => {
      const c = renderFooter();
      fireEvent.click(c.getByText("Mode"));
      const scroll = c.baseElement.querySelector(".lyra-list__scroll");
      expect(scroll?.contains(c.getByText("Frame sync"))).toBe(true);
      expect(scroll?.contains(c.getByText("Auto mode"))).toBe(false);
    });

    it("should select an option in the footer", () => {
      const onChange = vi.fn();
      const c = renderFooter(onChange);
      fireEvent.click(c.getByText("Mode"));
      fireEvent.click(c.getByText("Auto mode"));
      expect(onChange).toHaveBeenCalledWith("auto", expect.anything());
    });

    it("should keep an option in the footer when the search hides the rest", () => {
      const c = renderFooter();
      fireEvent.click(c.getByText("Mode"));
      fireEvent.change(c.getByPlaceholderText("Search Modes..."), {
        target: { value: "nothing" },
      });
      expect(c.getByText("Auto mode").closest("[hidden]")).toBeNull();
      expect(c.getByText("Frame sync").closest("[hidden]")).not.toBeNull();
    });
  });

  it("should filter the list when the search box is typed into", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.change(c.getByPlaceholderText("Search Test Items..."), {
      target: { value: "Second" },
    });
    const hidden = (text: string) => c.getByText(text).closest("[hidden]") != null;
    expect(hidden("Second Item")).toBe(false);
    expect(hidden("First Item")).toBe(true);
    expect(hidden("Third Item")).toBe(true);
  });

  it("should show the selected item's label in the trigger once closed", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("Third Item"));
    expect(c.queryByPlaceholderText("Search Test Items...")).toBeNull();
    expect(c.getByRole("button", { name: "Test Item Third Item" }).textContent).toBe(
      "Third Item",
    );
  });

  it("should show a fixed item's label in a label that fades on overflow", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.click(c.getByText("Third Item"));
    const label = c
      .getByRole("button", { name: "Test Item Third Item" })
      .querySelector(".lyra-select__label");
    expect(label?.classList).toContain("lyra-text--overflow-fade");
    expect(label?.textContent).toBe("Third Item");
  });

  it("should name the trigger by its resource while nothing is selected", () => {
    const c = render(<SelectSimple />);
    expect(c.getByRole("button", { name: "Test Item" })).toBeTruthy();
  });

  it("should say that no item matches when the search hides every item", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.change(c.getByPlaceholderText("Search Test Items..."), {
      target: { value: "zzz" },
    });
    expect(c.getByText('No Test Items match "zzz"')).toBeTruthy();
  });

  it("should name the search by searchName and the trigger by resourceName", () => {
    const c = render(
      <Select.Simple<string>
        value=""
        onChange={vi.fn()}
        resourceName="resistance configuration"
        searchName="configuration"
      >
        <Select.Item itemKey="1">First Item</Select.Item>
      </Select.Simple>,
    );
    fireEvent.click(c.getByLabelText("Resistance configuration"));
    expect(c.getByPlaceholderText("Search configurations...")).toBeTruthy();
  });

  it("should render string empty content as text", () => {
    const c = render(
      <Select.Simple<string>
        value=""
        onChange={vi.fn()}
        resourceName="page"
        emptyContent="No other pages"
      >
        {[]}
      </Select.Simple>,
    );
    fireEvent.click(c.getByLabelText("Page"));
    const empty = c.getByText("No other pages");
    expect(empty.tagName).toBe("P");
    expect(empty.querySelector("svg")).toBeNull();
  });

  it("should add a lowercase s to a resource name ending in an acronym", () => {
    const c = render(
      <Select.Simple<string> value="" onChange={vi.fn()} resourceName="PDO">
        <Select.Item itemKey="1">First Item</Select.Item>
      </Select.Simple>,
    );
    fireEvent.click(c.getByLabelText("PDO"));
    expect(c.getByPlaceholderText("Search PDOs...")).toBeTruthy();
  });

  it("should drop a trailing one-character identifier from the plural", () => {
    const c = render(
      <Select.Simple<string>
        value=""
        onChange={vi.fn()}
        resourceName="input terminal A"
      >
        <Select.Item itemKey="1">First Item</Select.Item>
      </Select.Simple>,
    );
    fireEvent.click(c.getByLabelText("Input terminal A"));
    expect(c.getByPlaceholderText("Search input terminals...")).toBeTruthy();
  });

  it("should clear the search when the dialog closes", () => {
    const c = render(<SelectSimple />);
    fireEvent.click(c.getByText("Test Item"));
    fireEvent.change(c.getByPlaceholderText("Search Test Items..."), {
      target: { value: "Second" },
    });
    fireEvent.click(c.getByText("Second Item"));
    fireEvent.click(c.getByRole("button", { name: "Test Item Second Item" }));
    expect(c.getByText("First Item").closest("[hidden]")).toBeNull();
  });

  it("should show a fixed label when nested in another list's row", () => {
    const c = render(
      <List.Frame data={["row"]}>
        <List.Scroll>
          <List.Items>
            {({ key }) => (
              <Select.Simple<string>
                key={key}
                value="b"
                onChange={vi.fn()}
                resourceName="Nested"
              >
                <Select.Item itemKey="a">Alpha</Select.Item>
                <Select.Item itemKey="b">Bravo</Select.Item>
              </Select.Simple>
            )}
          </List.Items>
        </List.Scroll>
      </List.Frame>,
    );
    expect(c.getByRole("button", { name: "Nested Bravo" }).textContent).toBe("Bravo");
  });

  describe("text value", () => {
    const Collapsible = () => {
      const [value, setValue] = useState("");
      return (
        <Select.Simple<string>
          value={value}
          onChange={setValue}
          resourceName="Level"
          triggerProps={{ collapsible: true }}
        >
          <Select.Item itemKey="high" textValue="High">
            <Icon.Add />
            <span>High</span>
          </Select.Item>
          <Select.Item itemKey="low">Low</Select.Item>
          <Select.Item itemKey="plus" textValue="Plus">
            <Icon.Add />
          </Select.Item>
        </Select.Simple>
      );
    };

    const collapse = (c: ReturnType<typeof render>, option: string): HTMLElement => {
      fireEvent.click(c.getByText("Level"));
      fireEvent.click(c.getByText(option));
      const trigger = c.getByRole("button", { name: `Level ${option}` });
      const label = trigger.querySelector<HTMLElement>(".lyra-select__label");
      if (label != null) label.style.display = "none";
      vi.useFakeTimers();
      fireEvent.pointerOver(trigger, { pointerType: "mouse" });
      act(() => {
        vi.advanceTimersByTime(2000);
      });
      vi.useRealTimers();
      return trigger;
    };

    const tooltip = (): string | null | undefined =>
      document.querySelector(".lyra-tooltip")?.textContent;

    it("should show an item's text value in a collapsed trigger's tooltip", () => {
      const c = render(<Collapsible />);
      collapse(c, "High");
      expect(tooltip()).toBe("High");
    });

    it("should default the text value to string children", () => {
      const c = render(<Collapsible />);
      collapse(c, "Low");
      expect(tooltip()).toBe("Low");
    });

    it("should match the search against the text value", () => {
      const c = render(<Collapsible />);
      fireEvent.click(c.getByText("Level"));
      fireEvent.change(c.getByPlaceholderText("Search Levels..."), {
        target: { value: "plus" },
      });
      const options = c.getAllByRole("option");
      expect(options.filter((o) => o.closest("[hidden]") == null)).toHaveLength(1);
      expect(c.getByText("High").closest("[hidden]")).not.toBeNull();
    });
  });

  describe("variant", () => {
    const trigger = (variant?: Input.Variant): HTMLElement => {
      const c = render(
        <Select.Simple<string>
          value="high"
          onChange={vi.fn()}
          resourceName="Level"
          triggerProps={{ variant }}
        >
          <Select.Item itemKey="high">High</Select.Item>
        </Select.Simple>,
      );
      return c.getByRole("button", { name: "Level High" });
    };

    it("should draw an outlined trigger by default", () => {
      expect(trigger().classList.contains("lyra-btn--outlined")).toBe(true);
    });

    it("should draw a shadow trigger with the shadow variant", () => {
      const { classList } = trigger("shadow");
      expect(classList.contains("lyra-btn--shadow")).toBe(true);
      expect(classList.contains("lyra-btn--outlined")).toBe(false);
    });

    it("should draw a text trigger with the text variant", () => {
      expect(trigger("text").classList.contains("lyra-btn--text")).toBe(true);
    });
  });

  it("should move the hover with the arrow keys through moveX", () => {
    const moveX = vi.fn();
    render(
      <Select.Simple<string>
        value="1"
        onChange={vi.fn()}
        resourceName="Test Item"
        visible
        initialHover={0}
        moveX={moveX}
      >
        <Select.Item itemKey="1">First Item</Select.Item>
        <Select.Item itemKey="2">Second Item</Select.Item>
      </Select.Simple>,
    );
    act(() => {
      fireEvent.keyDown(window, { key: "ArrowRight", code: "ArrowRight" });
    });
    expect(moveX).toHaveBeenCalledWith("1", "right");
  });

  describe("server rendering", () => {
    it("should hydrate the server HTML of a selected fixed item", async () => {
      const container = document.createElement("div");
      container.innerHTML = renderToString(<Fixed />);
      document.body.appendChild(container);
      const onRecoverableError = vi.fn();
      const root = await act(async () =>
        hydrateRoot(container, <Fixed />, { onRecoverableError }),
      );
      expect(onRecoverableError).not.toHaveBeenCalled();
      const trigger = container.querySelector(".lyra-dialog__trigger");
      expect(trigger?.textContent).toBe("First Item");
      act(() => root.unmount());
      container.remove();
    });
  });
});

describe("Select.Simple multiple", () => {
  beforeAll(() => {
    Element.prototype.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
  });
  const SelectMultiple = ({ onChange }: { onChange: (keys: string[]) => void }) => {
    const [value, setValue] = useState<string[]>([]);
    const handleChange = (keys: string[]) => {
      setValue(keys);
      onChange(keys);
    };
    return (
      <Select.Simple<string>
        multiple
        value={value}
        onChange={handleChange}
        icon={<Icon.Add aria-label="trigger icon" />}
        resourceName="mode"
      >
        <Select.Item itemKey="fast">Fast</Select.Item>
        <Select.Item itemKey="slow">Slow</Select.Item>
      </Select.Simple>
    );
  };

  it("should show the plural resource name as the placeholder", () => {
    const c = render(<SelectMultiple onChange={vi.fn()} />);
    expect(c.getByText("Modes")).toBeTruthy();
  });

  it("should select several items without closing the dialog", () => {
    const onChange = vi.fn();
    const c = render(<SelectMultiple onChange={onChange} />);
    fireEvent.click(c.getByText("Modes"));
    fireEvent.click(c.getByText("Fast"));
    fireEvent.click(c.getByText("Slow"));
    expect(onChange).toHaveBeenLastCalledWith(["fast", "slow"]);
  });

  it("should show each selected item as a tag without the trigger icon", () => {
    const c = render(<SelectMultiple onChange={vi.fn()} />);
    fireEvent.click(c.getByText("Modes"));
    fireEvent.click(c.getByText("Fast"));
    const tag = c.getByRole("button", { name: "Modes" }).querySelector(".lyra-tag");
    expect(tag?.textContent).toBe("Fast");
    expect(tag?.querySelector("[aria-label='trigger icon']")).toBeNull();
  });

  it("should clear a selected item with allowNone", () => {
    const onClear = vi.fn();
    const Clearable = (): ReactElement => {
      const [value, setValue] = useState<string | undefined>("1");
      const handleChange = (key: string | null) => {
        setValue(key ?? undefined);
        onClear(key);
      };
      return (
        <Select.Simple<string>
          value={value}
          onChange={handleChange}
          resourceName="Test Item"
          allowNone
        >
          <Select.Item itemKey="1">First Item</Select.Item>
        </Select.Simple>
      );
    };
    const c = render(<Clearable />);
    fireEvent.click(c.getByLabelText("Clear First Item"));
    expect(onClear).toHaveBeenLastCalledWith(null);
    expect(c.getByText("Test Item")).toBeTruthy();
  });

  describe("first paint", () => {
    // act runs every effect before returning, which hides what a browser would paint.
    // These specs mount outside it and read the page after each task, where a browser
    // may paint.
    beforeEach(disableActEnvironment);

    const paints = async (element: ReactElement): Promise<string[]> => {
      const container = document.createElement("div");
      document.body.appendChild(container);
      const seen: string[] = [];
      const read = (): string => {
        const trigger = container.querySelector(".lyra-dialog__trigger");
        const empty = document.body.textContent?.includes("No Test Items found");
        return `${trigger?.textContent}${empty === true ? " + empty" : ""}`;
      };
      const observer = new MutationObserver(() => seen.push(read()));
      observer.observe(document.body, {
        subtree: true,
        childList: true,
        characterData: true,
      });
      const root = createRoot(container);
      root.render(element);
      // A busy browser can take more than one task to commit the first render, so wait
      // for that commit before giving later renders time to land.
      await expect.poll(() => seen.length).toBeGreaterThan(0);
      await sleep.sleep(TimeSpan.milliseconds(50));
      observer.disconnect();
      root.unmount();
      container.remove();
      return seen;
    };

    it("should paint the selected fixed item in the trigger at once", async () => {
      expect(await paints(<Fixed />)).toEqual(["First Item"]);
    });

    it("should not paint the empty content when mounted open", async () => {
      expect(await paints(<Fixed initialVisible />)).toEqual(["First Item"]);
    });
  });
});

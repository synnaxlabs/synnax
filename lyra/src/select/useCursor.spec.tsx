// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record } from "@synnaxlabs/x";
import { act, fireEvent, render, renderHook } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import {
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { Dialog } from "@/dialog";
import { List } from "@/list";
import { Select } from "@/select";
import { Shortcut } from "@/shortcut";
import { mockGeometry } from "@/testutil";

const row = ({ key, ...rest }: List.ItemProps<string>): ReactElement => (
  <Select.Item key={key} {...rest}>
    {rest.itemKey}
  </Select.Item>
);

describe("Select keyboard hover", () => {
  const DATA = ["alpha", "bravo", "charlie"];

  interface RenderHoverOptions {
    initialHover?: number;
    keysActive?: Shortcut.Condition;
    dialog?: boolean;
    areaActive?: boolean;
  }

  const renderHover = (
    data: string[],
    onSelect: (key: string) => void,
    {
      initialHover,
      keysActive,
      dialog = true,
      areaActive = true,
    }: RenderHoverOptions = {},
  ) => {
    const wrapper = ({ children }: PropsWithChildren): ReactElement => {
      const content = (
        <Select.Frame
          data={data}
          onChange={(key: string) => onSelect(key)}
          initialHover={initialHover}
          keysActive={keysActive}
        >
          {children}
          <List.Scroll>
            <Select.Items<string>>{row}</Select.Items>
          </List.Scroll>
        </Select.Frame>
      );
      return (
        <Shortcut.Provider>
          <Shortcut.Area active={areaActive}>
            {dialog ? <Dialog.Frame visible>{content}</Dialog.Frame> : content}
          </Shortcut.Area>
        </Shortcut.Provider>
      );
    };
    const { result, unmount } = renderHook(() => Select.useContext<string>(), {
      wrapper,
    });
    return { hover: () => result.current.getState().hover, unmount };
  };

  const keyDown = (key: string): void => {
    fireEvent.keyDown(window, { key });
  };
  const keyUp = (key: string): void => {
    fireEvent.keyUp(window, { key });
  };

  it("should shift the hover position of the list when the down arrow is pressed", () => {
    const { hover } = renderHover(DATA, vi.fn());
    keyDown("ArrowDown");
    expect(hover()).toBe("alpha");
  });

  it("should ignore keys while an area around it is inactive", () => {
    const { hover } = renderHover(DATA, vi.fn(), { areaActive: false });
    keyDown("ArrowDown");
    expect(hover()).toBeUndefined();
  });

  it("should accept an initial hover value", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 1 });
    expect(hover()).toBe("bravo");
  });

  it("should shift the hover position of the list when the up arrow is pressed", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 1 });
    keyDown("ArrowUp");
    expect(hover()).toBe("alpha");
  });

  it("should select the item when the enter key is pressed", () => {
    const onSelect = vi.fn();
    renderHover(DATA, onSelect, { initialHover: 1 });
    keyDown("Enter");
    expect(onSelect).toHaveBeenCalledWith("bravo");
  });

  it.each([{ isComposing: true }, { keyCode: 229 }])(
    "should select nothing on an Enter that an input method takes (%o)",
    (init) => {
      const onSelect = vi.fn();
      renderHover(DATA, onSelect, { initialHover: 1 });
      fireEvent.keyDown(window, { key: "Enter", ...init });
      expect(onSelect).not.toHaveBeenCalled();
    },
  );

  it("should move the hover index to 0 when the initial hover is beyond the length of the list", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 10 });
    expect(hover()).toBe("alpha");
  });

  const tap = (key: string): void => {
    keyDown(key);
    keyUp(key);
  };

  it("should move the hover to the ends on Home and End", () => {
    const { hover } = renderHover(DATA, vi.fn());
    tap("End");
    expect(hover()).toBe("charlie");
    tap("Home");
    expect(hover()).toBe("alpha");
  });

  it("should leave Home and End to a focused text field", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 1 });
    const input = document.createElement("input");
    document.body.appendChild(input);
    onTestFinished(() => input.remove());
    fireEvent.keyDown(input, { key: "End", code: "End" });
    expect(hover()).toBe("bravo");
  });

  it("should keep the arrows from moving the caret of a focused text field", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 1 });
    const input = document.createElement("input");
    document.body.appendChild(input);
    onTestFinished(() => input.remove());
    expect(fireEvent.keyDown(input, { key: "ArrowUp", code: "ArrowUp" })).toBe(false);
    expect(hover()).toBe("alpha");
  });

  it("should wrap around on a new press at either end", () => {
    const { hover } = renderHover(DATA, vi.fn(), { initialHover: 2 });
    tap("ArrowDown");
    expect(hover()).toBe("alpha");
    tap("ArrowUp");
    expect(hover()).toBe("charlie");
  });

  describe("held key", () => {
    beforeEach(() => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
    });

    // The OS repeats a held key, and the cursor then repeats it at its own pace.
    const hold = (key: string): void => {
      keyDown(key);
      fireEvent.keyDown(window, { key, repeat: true });
    };

    it("should repeat until the last option, then stop", () => {
      const { hover } = renderHover(DATA, vi.fn());
      hold("ArrowDown");
      expect(hover()).toBe("alpha");
      act(() => {
        vi.advanceTimersByTime(300);
      });
      expect(hover()).toBe("bravo");
      act(() => {
        vi.advanceTimersByTime(100);
      });
      expect(hover()).toBe("charlie");
      act(() => {
        vi.advanceTimersByTime(200);
      });
      expect(hover()).toBe("charlie");
    });

    it("should stop repeating when the keys turn off before the release", () => {
      let enabled = true;
      const { hover } = renderHover(DATA, vi.fn(), {
        dialog: false,
        keysActive: () => enabled,
      });
      keyDown("ArrowDown");
      enabled = false;
      keyUp("ArrowDown");
      act(() => {
        vi.advanceTimersByTime(1000);
      });
      expect(hover()).toBe("alpha");
    });

    it("should move once on a press the OS does not repeat", () => {
      const { hover } = renderHover(DATA, vi.fn());
      keyDown("ArrowDown");
      act(() => {
        vi.advanceTimersByTime(1000);
      });
      expect(hover()).toBe("alpha");
    });

    it("should stop repeating after it unmounts", () => {
      const { hover, unmount } = renderHover(DATA, vi.fn());
      hold("ArrowDown");
      act(() => {
        vi.advanceTimersByTime(300);
      });
      expect(hover()).toBe("bravo");
      unmount();
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  describe("pointer", () => {
    const move = (key: string, clientX: number): void => {
      const item = document.getElementById(key);
      if (item == null) throw new Error(`no item ${key}`);
      fireEvent.pointerMove(item, { pointerType: "mouse", clientX });
    };

    // The first move only sets the position that the next move leaves.
    const point = (key: string): void => {
      move(key, 1);
      move(key, 2);
    };

    it("should move the hover onto the item under the pointer", () => {
      const { hover } = renderHover(DATA, vi.fn(), { initialHover: 0 });
      point("bravo");
      expect(hover()).toBe("bravo");
    });

    it("should move the arrow keys on from the item under the pointer", () => {
      const { hover } = renderHover(DATA, vi.fn());
      point("bravo");
      keyDown("ArrowDown");
      expect(hover()).toBe("charlie");
    });

    it("should select the item under the pointer when the enter key is pressed", () => {
      const onSelect = vi.fn();
      renderHover(DATA, onSelect, { initialHover: 0 });
      point("charlie");
      keyDown("Enter");
      expect(onSelect).toHaveBeenCalledWith("charlie");
    });

    it("should ignore the pointer while the keyboard triggers are off", () => {
      const { hover } = renderHover(DATA, vi.fn(), { dialog: false });
      point("bravo");
      expect(hover()).toBeUndefined();
    });

    it("should not watch the pointer while the keyboard triggers are turned off", () => {
      const listen = vi.spyOn(window, "addEventListener");
      onTestFinished(() => listen.mockRestore());
      renderHover(DATA, vi.fn(), { keysActive: false });
      const events = listen.mock.calls.map(([type]) => type);
      expect(events).not.toContain("pointermove");
    });

    it("should ignore the first move after the list opens", () => {
      const { hover } = renderHover(DATA, vi.fn(), { initialHover: 0 });
      move("bravo", 1);
      expect(hover()).toBe("alpha");
    });

    it("should ignore a move that leaves the pointer in place", () => {
      const { hover } = renderHover(DATA, vi.fn());
      point("alpha");
      keyDown("ArrowDown");
      move("charlie", 2);
      expect(hover()).toBe("bravo");
    });
  });

  describe("keysActive", () => {
    it("should ignore keyboard triggers outside a dialog by default", () => {
      const onSelect = vi.fn();
      const { hover } = renderHover(DATA, onSelect, {
        initialHover: 0,
        dialog: false,
      });
      keyDown("ArrowDown");
      expect(hover()).toBe("alpha");
      keyDown("Enter");
      expect(onSelect).not.toHaveBeenCalled();
    });

    it("should answer keyboard triggers outside a dialog when enabled", () => {
      const onSelect = vi.fn();
      const { hover } = renderHover(DATA, onSelect, {
        initialHover: 0,
        dialog: false,
        keysActive: true,
      });
      keyDown("ArrowDown");
      keyUp("ArrowDown");
      expect(hover()).toBe("bravo");
      keyDown("Enter");
      expect(onSelect).toHaveBeenCalledWith("bravo");
    });

    it("should resolve a condition getter when the trigger fires", () => {
      let enabled = false;
      const { hover } = renderHover(DATA, vi.fn(), {
        initialHover: 0,
        dialog: false,
        keysActive: () => enabled,
      });
      keyDown("ArrowDown");
      keyUp("ArrowDown");
      expect(hover()).toBe("alpha");
      enabled = true;
      keyDown("ArrowDown");
      expect(hover()).toBe("bravo");
    });
  });

  describe("menu keys", () => {
    const SHIFT_F10 = { key: "F10", code: "F10", shiftKey: true };
    const MENU_KEY = { key: "ContextMenu", code: "ContextMenu" };

    const renderMenuCursor = (initialHover: number, areaActive = true) => {
      const contextMenu = vi.fn();
      const order: Select.Order<string> = {
        getOrder: () => DATA,
        subscribe: () => () => {},
        scrollTo: vi.fn(),
        click: vi.fn(),
        contextMenu,
        hasMenu: (key) => key === "bravo",
      };
      renderHook(() => Select.useCursor({ order, initialHover, keysActive: true }), {
        wrapper: ({ children }: PropsWithChildren): ReactElement => (
          <Shortcut.Provider>
            <Shortcut.Area active={areaActive}>{children}</Shortcut.Area>
          </Shortcut.Provider>
        ),
      });
      return contextMenu;
    };

    it("should open the menu of the hovered option on a press of Shift+F10", () => {
      const contextMenu = renderMenuCursor(1);
      expect(fireEvent.keyDown(window, SHIFT_F10)).toBe(false);
      expect(contextMenu).toHaveBeenCalledExactlyOnceWith("bravo");
    });

    it("should open the menu of the hovered option on a release of the Menu key", () => {
      const contextMenu = renderMenuCursor(1);
      expect(fireEvent.keyDown(window, MENU_KEY)).toBe(false);
      expect(contextMenu).not.toHaveBeenCalled();
      expect(fireEvent.keyUp(window, MENU_KEY)).toBe(false);
      expect(contextMenu).toHaveBeenCalledExactlyOnceWith("bravo");
    });

    it.each([
      { name: "the hovered option has no menu", hover: 0, areaActive: true },
      { name: "no option holds the hover", hover: -1, areaActive: true },
      { name: "an area around it is inactive", hover: 1, areaActive: false },
    ])("should ignore the menu keys while $name", ({ hover, areaActive }) => {
      const contextMenu = renderMenuCursor(hover, areaActive);
      expect(fireEvent.keyDown(window, SHIFT_F10)).toBe(true);
      expect(fireEvent.keyDown(window, MENU_KEY)).toBe(true);
      expect(fireEvent.keyUp(window, MENU_KEY)).toBe(true);
      expect(contextMenu).not.toHaveBeenCalled();
    });
  });

  describe("Enter", () => {
    beforeAll(() => mockGeometry(100, 100));

    const renderRows = (
      data: string[],
      onChange: (key: string) => void,
      item: (props: List.ItemProps<string>) => ReactElement = row,
      virtual = false,
    ) =>
      render(
        <Dialog.Frame visible>
          <Select.Frame
            data={data}
            onChange={(key: string) => onChange(key)}
            initialHover={0}
            itemHeight={33}
            virtual={virtual}
          >
            <List.Scroll>
              <Select.Items<string>>{item}</Select.Items>
            </List.Scroll>
          </Select.Frame>
        </Dialog.Frame>,
      );

    const pressEnter = (): void => {
      act(() => {
        fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
      });
      act(() => {
        fireEvent.keyUp(window, { key: "Enter", code: "Enter" });
      });
    };

    it("should run the hovered item's own onSelect and onClick", () => {
      const onChange = vi.fn();
      const onSelect = vi.fn();
      const onClick = vi.fn();
      renderRows(DATA, onChange, ({ key, ...rest }) => (
        <Select.Item key={key} {...rest} onSelect={onSelect} onClick={onClick}>
          {rest.itemKey}
        </Select.Item>
      ));
      pressEnter();
      expect(onSelect).toHaveBeenCalledTimes(1);
      expect(onSelect.mock.calls[0][0]).toBe("alpha");
      expect(onClick).toHaveBeenCalledTimes(1);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should not select a hovered item that prevents clicks", () => {
      const onChange = vi.fn();
      renderRows(DATA, onChange, ({ key, ...rest }) => (
        <Select.Item key={key} {...rest} preventClick>
          {rest.itemKey}
        </Select.Item>
      ));
      pressEnter();
      expect(onChange).not.toHaveBeenCalled();
    });

    /** Renders a virtual list of 300 rows that hovers its last row. */
    const renderHoveredLast = () => {
      const onFetchMore = vi.fn();
      const data = Array.from({ length: 300 }, (_, k) => `${k}`);
      const c = render(
        <Dialog.Frame visible>
          <Select.Frame
            data={data}
            onChange={vi.fn()}
            onFetchMore={onFetchMore}
            initialHover={data.length - 1}
            itemHeight={33}
            virtual
          >
            <List.Scroll>
              <Select.Items<string>>{row}</Select.Items>
            </List.Scroll>
          </Select.Frame>
        </Dialog.Frame>,
      );
      const scroller = c.container.querySelector<HTMLElement>(".lyra-list__scroll");
      if (scroller == null) throw new Error("scroll container not found");
      return { c, data, onFetchMore, scroller };
    };

    it("should not fetch more when only the pinned last row is mounted", () => {
      const { c, onFetchMore, scroller } = renderHoveredLast();
      act(() => {
        scroller.scrollTop = 33;
        fireEvent.scroll(scroller);
      });
      expect(c.queryByText("299", { exact: true })).not.toBeNull();
      const calls = onFetchMore.mock.calls.length;
      act(() => {
        scroller.scrollTop = 66;
        fireEvent.scroll(scroller);
      });
      expect(onFetchMore).toHaveBeenCalledTimes(calls);
    });

    it("should fetch more when the hovered last item scrolls into view", () => {
      const { data, onFetchMore, scroller } = renderHoveredLast();
      const calls = onFetchMore.mock.calls.length;
      act(() => {
        scroller.scrollTop = data.length * 33 - 100;
        fireEvent.scroll(scroller);
      });
      expect(onFetchMore.mock.calls.length).toBeGreaterThan(calls);
    });

    it("should click an initial hover that starts out of view", () => {
      const onChange = vi.fn();
      const data = Array.from({ length: 300 }, (_, i) => `${i}`);
      const c = render(
        <Dialog.Frame visible>
          <Select.Frame
            data={data}
            onChange={(key: string) => onChange(key)}
            initialHover={200}
            itemHeight={33}
            virtual
          >
            <List.Scroll>
              <Select.Items<string>>{row}</Select.Items>
            </List.Scroll>
          </Select.Frame>
        </Dialog.Frame>,
      );
      expect(c.queryByText("199", { exact: true })).toBeNull();
      pressEnter();
      expect(onChange).toHaveBeenCalledTimes(1);
      expect(onChange).toHaveBeenCalledWith("200");
    });

    it("should keep the hovered row mounted and click it after it scrolls out of view", () => {
      const onChange = vi.fn();
      const data = Array.from({ length: 300 }, (_, i) => `${i}`);
      const c = renderRows(data, onChange, row, true);
      const scroller = c.container.querySelector<HTMLElement>(".lyra-list__scroll");
      if (scroller == null) throw new Error("scroll container not found");
      act(() => {
        scroller.scrollTop = 200 * 33;
        fireEvent.scroll(scroller);
      });
      expect(c.queryByText("1", { exact: true })).toBeNull();
      expect(c.queryByText("0", { exact: true })).not.toBeNull();
      pressEnter();
      expect(onChange).toHaveBeenCalledTimes(1);
      expect(onChange).toHaveBeenCalledWith("0");
    });
  });
});

describe("Select.useCursor", () => {
  const OPTIONS = ["alpha", "bravo"];
  const getOrder = () => OPTIONS;
  const subscribe = () => () => {};

  it("should move a hover through options outside a list", () => {
    const click = vi.fn();
    const { result } = renderHook(() =>
      Select.useCursor({
        order: { getOrder, subscribe, scrollTo: vi.fn(), click },
        keysActive: true,
      }),
    );
    fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
    fireEvent.keyUp(window, { key: "ArrowDown", code: "ArrowDown" });
    expect(result.current.hover).toBe("alpha");
    fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
    expect(click).toHaveBeenCalledExactlyOnceWith("alpha");
  });

  const focusButton = (expanded?: boolean): HTMLButtonElement => {
    const button = document.createElement("button");
    if (expanded != null) button.setAttribute("aria-expanded", String(expanded));
    document.body.append(button);
    onTestFinished(() => button.remove());
    button.focus();
    return button;
  };

  const renderCursor = (click: (key: string) => void) =>
    renderHook(() =>
      Select.useCursor({
        order: { getOrder, subscribe, scrollTo: vi.fn(), click },
        keysActive: true,
      }),
    );

  const hoverFirst = (): void => {
    fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
    fireEvent.keyUp(window, { key: "ArrowDown", code: "ArrowDown" });
  };

  it("should leave Enter to a focused button when nothing is hovered", () => {
    const click = vi.fn();
    renderCursor(click);
    const button = focusButton();
    expect(fireEvent.keyDown(button, { key: "Enter", code: "Enter" })).toBe(true);
    expect(click).not.toHaveBeenCalled();
  });

  it("should leave Enter to a focused button that did not open the options", () => {
    const click = vi.fn();
    renderCursor(click);
    hoverFirst();
    const button = focusButton(false);
    expect(fireEvent.keyDown(button, { key: "Enter", code: "Enter" })).toBe(true);
    expect(click).not.toHaveBeenCalled();
  });

  it("should click the hover on Enter from the button that opened the options", () => {
    const click = vi.fn();
    renderCursor(click);
    hoverFirst();
    const button = focusButton(true);
    expect(fireEvent.keyDown(button, { key: "Enter", code: "Enter" })).toBe(false);
    expect(click).toHaveBeenCalledExactlyOnceWith("alpha");
  });

  it("should put a hover back on its start only when the search text changes", () => {
    let options = OPTIONS;
    const { result, rerender } = renderHook(
      ({ searchText }: { searchText: string }) =>
        Select.useCursor({
          order: {
            getOrder: () => options,
            subscribe,
            scrollTo: vi.fn(),
            click: vi.fn(),
          },
          initialHover: 0,
          searchText,
          keysActive: true,
        }),
      { initialProps: { searchText: "" } },
    );
    fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
    fireEvent.keyUp(window, { key: "ArrowDown", code: "ArrowDown" });
    options = ["zulu", ...OPTIONS];
    rerender({ searchText: "" });
    expect(result.current.hover).toBe("bravo");
    rerender({ searchText: "a" });
    expect(result.current.hover).toBe("zulu");
  });

  it("should forget a pointer move after it stops tracking the pointer", () => {
    const { result, rerender } = renderHook(
      ({ keysActive }: { keysActive: boolean }) =>
        Select.useCursor({
          order: { getOrder, subscribe, scrollTo: vi.fn(), click: vi.fn() },
          keysActive,
        }),
      { initialProps: { keysActive: true } },
    );
    fireEvent.pointerMove(window, { clientX: 1 });
    fireEvent.pointerMove(window, { clientX: 2 });
    rerender({ keysActive: false });
    rerender({ keysActive: true });
    act(() => result.current.setHover("bravo"));
    expect(result.current.hover).toBeUndefined();
  });

  it("should not re-render when the options change around its target", () => {
    let notify = (): void => {};
    const listen = (listener: () => void) => {
      notify = listener;
      return () => {};
    };
    let renders = 0;
    renderHook(() => {
      renders++;
      return Select.useCursor({
        order: { getOrder, subscribe: listen, scrollTo: vi.fn(), click: vi.fn() },
        initialHover: 0,
      });
    });
    const mounted = renders;
    act(() => notify());
    expect(renders).toBe(mounted);
  });

  it("should subscribe a selection to its order once across renders", () => {
    const onSubscribe = vi.fn(() => () => {});
    const { rerender } = renderHook(() =>
      Select.useCursor({
        cursor: "selection",
        order: {
          getOrder,
          subscribe: onSubscribe,
          scrollTo: vi.fn(),
          click: vi.fn(),
          doubleClick: vi.fn(),
          contextMenu: vi.fn(),
        },
        selected: ["alpha"],
        select: vi.fn(),
      }),
    );
    rerender();
    rerender();
    expect(onSubscribe).toHaveBeenCalledOnce();
  });
});

describe("Select keyboard selection", () => {
  const DATA = ["alpha", "bravo", "charlie"];

  const KeyList = ({ onDoubleClick }: { onDoubleClick: (key: string) => void }) => {
    const keyboard = Select.useKeyboard();
    return (
      <List.Scroll tabIndex={0} aria-label="options" {...keyboard}>
        <Select.Items<string>>
          {({ key, ...rest }) => (
            <Select.Item
              key={key}
              {...rest}
              onDoubleClick={() => onDoubleClick(rest.itemKey)}
            >
              {rest.itemKey}
            </Select.Item>
          )}
        </Select.Items>
      </List.Scroll>
    );
  };

  const Component = ({ onDoubleClick }: { onDoubleClick: (key: string) => void }) => {
    const [value, setValue] = useState<string | null>(null);
    return (
      <>
        <Select.Frame<string, record.Keyed<string>>
          data={DATA}
          value={value ?? undefined}
          onChange={setValue}
          allowNone
          cursor="selection"
        >
          <KeyList onDoubleClick={onDoubleClick} />
        </Select.Frame>
        <button onClick={() => setValue("bravo")}>Select bravo</button>
      </>
    );
  };

  const renderList = (onDoubleClick: (key: string) => void = vi.fn()) => {
    const c = render(<Component onDoubleClick={onDoubleClick} />);
    const list = c.getByLabelText("options");
    const press = (key: string): void => {
      fireEvent.keyDown(list, { key });
      fireEvent.keyUp(list, { key });
    };
    const selected = (): string[] =>
      c
        .queryAllByRole("option", { selected: true })
        .map(({ textContent }) => textContent ?? "");
    const selectBravo = () => fireEvent.click(c.getByText("Select bravo"));
    return { press, selected, selectBravo };
  };

  it("should move the selection with the keys of the focused list", () => {
    const { press, selected } = renderList();
    press("ArrowDown");
    press("ArrowDown");
    expect(selected()).toEqual(["bravo"]);
    press("Home");
    expect(selected()).toEqual(["alpha"]);
  });

  it("should leave the selection alone on keys pressed elsewhere in the window", () => {
    const { selected } = renderList();
    fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
    expect(selected()).toEqual([]);
  });

  it("should move on from a selection that changes without the keys", () => {
    const { press, selected, selectBravo } = renderList();
    press("ArrowDown");
    selectBravo();
    press("ArrowDown");
    expect(selected()).toEqual(["charlie"]);
  });

  it("should double-click the selected item on Enter", () => {
    const onDoubleClick = vi.fn();
    const { press } = renderList(onDoubleClick);
    press("Enter");
    expect(onDoubleClick).not.toHaveBeenCalled();
    press("ArrowDown");
    press("Enter");
    expect(onDoubleClick).toHaveBeenCalledExactlyOnceWith("alpha");
  });
});

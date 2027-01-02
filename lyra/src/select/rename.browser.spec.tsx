// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, type ReactNode, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Button } from "@/button";
import { Component } from "@/component";
import { Dialog } from "@/dialog";
import { List } from "@/list";
import { Menu } from "@/menu";
import { Select } from "@/select";
import { TEST_DATA, type TestEntry } from "@/select/testutil";
import { Shortcut } from "@/shortcut";
import { renderThemed } from "@/styletest";
import { disableActEnvironment } from "@/testutil";

disableActEnvironment();

type RenderMenu = NonNullable<Menu.ContextMenuProps["menu"]>;

const item = Component.renderProp((props: List.ItemProps<string>): ReactElement => {
  const entry = List.useItem<string, TestEntry>(props.itemKey);
  return (
    <Select.Item {...props}>
      <Select.ItemName itemKey={props.itemKey}>{entry?.name}</Select.ItemName>
    </Select.Item>
  );
});

const onChange = vi.fn();
const onRename = vi.fn();

const useProps = () => {
  const [entries, setEntries] = useState(TEST_DATA);
  const { data, getItem, search } = List.useStaticData<string, TestEntry>({
    data: entries,
  });
  const menu: RenderMenu = ({ keys: [key], editName }) => (
    <Menu.Menu>
      <Menu.Item
        itemKey="rename"
        onClick={() => {
          void editName?.(async (name) => {
            onRename(name);
            // The new name arrives after the save ends.
            setTimeout(
              () =>
                setEntries((prev) =>
                  prev.map((e) => (e.key === key ? { key, name } : e)),
                ),
              50,
            );
            return await Promise.resolve(true);
          });
        }}
      >
        Rename
      </Menu.Item>
    </Menu.Menu>
  );
  return {
    data,
    getItem,
    onSearch: search,
    resourceName: "item",
    triggerProps: { menu },
    menu,
    closeOnMenuItem: true,
  };
};

interface SingleProps {
  renderEndContent?: () => ReactNode;
}

const Single = ({ renderEndContent }: SingleProps): ReactElement => {
  const [value, setValue] = useState<string | undefined>("1");
  const { triggerProps, ...rest } = useProps();
  return (
    <Select.Single<string, TestEntry>
      {...rest}
      triggerProps={{ ...triggerProps, renderEndContent }}
      allowNone
      value={value}
      onChange={(next: string | undefined) => {
        onChange(next);
        setValue(next);
      }}
    >
      {item}
    </Select.Single>
  );
};

interface MultipleProps {
  initial?: string[];
}

const Multiple = ({ initial = ["1", "2"] }: MultipleProps): ReactElement => {
  const [value, setValue] = useState<string[]>(initial);
  return (
    <Select.Multiple<string, TestEntry>
      {...useProps()}
      value={value}
      onChange={(next: string[]) => {
        onChange(next);
        setValue(next);
      }}
    >
      {item}
    </Select.Multiple>
  );
};

const rename = async (target: Element): Promise<HTMLElement> => {
  await userEvent.click(target, { button: "right" });
  await userEvent.click(await screen.findByText("Rename"));
  return await waitFor(() => {
    const active = document.activeElement;
    if (!(active instanceof HTMLElement) || !active.isContentEditable)
      throw new Error("no name is under edit");
    return active;
  });
};

// Selects text in the name with a drag that ends past the end of its box, in what holds
// the name.
const dragPast = async (name: HTMLElement, holder: HTMLElement): Promise<void> => {
  const box = name.getBoundingClientRect();
  const outer = holder.getBoundingClientRect();
  await userEvent.dragAndDrop(name, holder, {
    sourcePosition: { x: 5, y: box.height / 2 },
    targetPosition: { x: box.right - outer.left + 20, y: outer.height / 2 },
  });
};

// What opens the context menu of an item that is not under edit.
const MENU_GESTURES: { title: string; act: (name: HTMLElement) => Promise<void> }[] = [
  { title: "the Menu key", act: async () => await userEvent.keyboard("{ContextMenu}") },
  {
    title: "Shift+F10",
    act: async () => await userEvent.keyboard("{Shift>}{F10}{/Shift}"),
  },
  {
    title: "a right click",
    act: async (name) => await userEvent.click(name, { button: "right" }),
  },
];

const selected = (): string => window.getSelection()?.toString() ?? "";

const countEditors = (): number =>
  document.querySelectorAll(".lyra-text--editable").length;

describe("Select rename", () => {
  beforeEach(() => {
    onChange.mockClear();
    onRename.mockClear();
  });

  describe("the chosen item of a single select", () => {
    beforeEach(() => {
      render(<Single />, { wrapper: Shortcut.Provider });
    });
    const trigger = () => {
      const el = document.querySelector<HTMLElement>('[aria-haspopup="dialog"]');
      if (el == null) throw new Error("no trigger");
      return el;
    };

    it("should edit the name in the field", async () => {
      const name = await rename(trigger());
      expect(selected()).toEqual("First Item");
      await userEvent.keyboard("Main  valve 2");
      expect(name.textContent.replaceAll("\u00a0", " ")).toEqual("Main  valve 2");
      await userEvent.keyboard("{Backspace}{ArrowLeft}{ArrowUp}{ArrowDown}{Delete}3");
      expect(screen.queryByRole("dialog")).toBeNull();
      await userEvent.keyboard("{Enter}");
      await waitFor(() => expect(onRename).toHaveBeenCalledOnce());
      expect(onRename.mock.calls[0][0]).toMatch(/^Main\s+valve\s*3?/);
      expect(document.activeElement).toBe(trigger());
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should keep the name on Escape", async () => {
      await rename(trigger());
      await userEvent.keyboard("Other{Escape}");
      expect(onRename).not.toHaveBeenCalled();
      expect(trigger().textContent).toEqual("First Item");
      expect(document.activeElement).toBe(trigger());
    });

    it("should save on a click outside", async () => {
      await rename(trigger());
      await userEvent.keyboard("Other");
      await userEvent.click(document.body, { position: { x: 400, y: 400 } });
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("should move the caret on a click in the name", async () => {
      const name = await rename(trigger());
      await userEvent.click(name);
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(document.activeElement).toBe(name);
      expect(selected()).toEqual("");
      await userEvent.keyboard("{Escape}");
    });

    it("should keep the edit when a drag that selects text ends in the field", async () => {
      const name = await rename(trigger());
      await dragPast(name, trigger());
      expect(document.activeElement).toBe(name);
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it.each(MENU_GESTURES)(
      "should go on with the edit after $title",
      async ({ act }) => {
        const name = await rename(trigger());
        await userEvent.keyboard("Other");
        await act(name);
        expect(screen.queryByRole("menu")).toBeNull();
        expect(document.activeElement).toBe(name);
        expect(onRename).not.toHaveBeenCalled();
        await userEvent.keyboard("{Enter}");
        await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      },
    );

    it("should close an open list and edit the name", async () => {
      await userEvent.click(trigger());
      await screen.findByRole("dialog");
      await rename(trigger());
      expect(screen.queryByRole("dialog")).toBeNull();
      await userEvent.keyboard("Other{Enter}");
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      expect(document.activeElement).toBe(trigger());
    });
  });

  it("should not square a name of one letter", async () => {
    await renderThemed(<Select.ItemName itemKey="1">A</Select.ItemName>);
    expect(screen.getByText("A").classList.contains("lyra--square")).toBe(false);
  });

  it("should fit the edit box to the name and move nothing beside it", async () => {
    await renderThemed(
      <Shortcut.Provider>
        <div style={{ display: "flex", flexDirection: "column", width: 300 }}>
          <Single renderEndContent={() => <span data-testid="end">Offline</span>} />
        </div>
      </Shortcut.Provider>,
    );
    const end = screen.getByTestId("end").getBoundingClientRect();
    const label = screen.getByText("First Item").getBoundingClientRect();
    const name = await rename(screen.getByText("First Item"));
    const text = document.createRange();
    text.selectNodeContents(name);
    const box = name.getBoundingClientRect();
    expect(box.width).toBeCloseTo(text.getBoundingClientRect().width, 0);
    expect(box.left).toBeCloseTo(label.left, 0);
    expect(box.top).toBeCloseTo(label.top, 0);
    await userEvent.keyboard("A name far wider than the field that holds it, by a lot");
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(end.left);
    expect(name.scrollLeft).toBeGreaterThan(0);
    expect(screen.getByTestId("end").getBoundingClientRect().left).toBe(end.left);
    await userEvent.keyboard("{Escape}");
  });

  it("should mount an editor only for the name under edit", async () => {
    render(
      <>
        <Single />
        <Single />
        <Multiple />
      </>,
      { wrapper: Shortcut.Provider },
    );
    expect(countEditors()).toBe(0);
    await rename(screen.getByText("Second Item"));
    expect(countEditors()).toBe(1);
    await userEvent.keyboard("Other{Enter}");
    await waitFor(() => expect(countEditors()).toBe(0));
    await userEvent.click(screen.getAllByText("First Item")[0]);
    await screen.findByRole("dialog");
    expect(countEditors()).toBe(0);
  });

  describe("an option of an open list", () => {
    const search = () => screen.getByRole<HTMLInputElement>("textbox");
    const option = (name: string) => {
      const el = screen
        .getAllByRole("option")
        .find(({ textContent }) => textContent === name);
      if (el == null) throw new Error(`no option ${name}`);
      return el;
    };
    beforeEach(async () => {
      await renderThemed(
        <Shortcut.Provider>
          <div style={{ width: 300 }}>
            <Single />
          </div>
        </Shortcut.Provider>,
      );
      await userEvent.click(screen.getByText("First Item"));
      await screen.findByRole("dialog");
      await waitFor(() => expect(document.activeElement).toBe(search()));
    });

    it("should edit the name in the option and keep the list open", async () => {
      const name = await rename(option("Second Item"));
      expect(option("Second Item").contains(name)).toBe(true);
      expect(selected()).toEqual("Second Item");
      await userEvent.keyboard("Main valve 2{ArrowUp}{ArrowDown}{Enter}");
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Main valve 2"));
      await waitFor(() => expect(countEditors()).toBe(0));
      expect(option("Main valve 2")).toBeTruthy();
      expect(document.activeElement).toBe(search());
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should never show the old name again after a save", async () => {
      const el = option("Second Item");
      await rename(el);
      const shown = new Set<string>();
      const observer = new MutationObserver(() => shown.add(el.textContent));
      await userEvent.keyboard("Other");
      observer.observe(el, { subtree: true, childList: true, characterData: true });
      await userEvent.keyboard("{Enter}");
      await waitFor(() => expect(countEditors()).toBe(0));
      observer.disconnect();
      expect([...shown]).toEqual(["Other"]);
    });

    it("should end the edit once the new name arrives", async () => {
      await rename(option("Second Item"));
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        await userEvent.keyboard("Other{Enter}");
        expect(countEditors()).toBe(1);
        // The clock stops when the name arrives, before the limit of the wait for it.
        await act(async () => await vi.advanceTimersByTimeAsync(50));
        expect(countEditors()).toBe(0);
      } finally {
        vi.useRealTimers();
      }
    });

    it("should end only the edit on Escape", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other{Escape}");
      await waitFor(() => expect(countEditors()).toBe(0));
      expect(onRename).not.toHaveBeenCalled();
      expect(option("Second Item")).toBeTruthy();
      expect(document.activeElement).toBe(search());
      await userEvent.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should give the keys back to the options after the edit", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other{Enter}");
      await waitFor(() => expect(countEditors()).toBe(0));
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await waitFor(() => expect(onChange).toHaveBeenCalledWith("2"));
    });

    it("should answer a key as soon as the edit ends", async () => {
      await rename(option("Second Item"));
      // The observer runs right after React removes the editor, before any other task.
      const ended = new Promise<void>((resolve) => {
        const observer = new MutationObserver(() => {
          if (countEditors() > 0) return;
          observer.disconnect();
          fireEvent.keyDown(search(), { key: "ArrowDown" });
          fireEvent.keyUp(search(), { key: "ArrowDown" });
          fireEvent.keyDown(search(), { key: "Enter" });
          resolve();
        });
        observer.observe(document.body, { subtree: true, childList: true });
      });
      await userEvent.keyboard("Other{Enter}");
      await ended;
      expect(onChange).toHaveBeenCalledWith("2");
    });

    it("should move the caret on a click in the name", async () => {
      const name = await rename(option("Second Item"));
      await userEvent.click(name);
      expect(document.activeElement).toBe(name);
      expect(selected()).toEqual("");
      expect(onChange).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeTruthy();
    });

    it("should keep the edit when a drag that selects text ends in the option", async () => {
      const el = option("Second Item");
      const name = await rename(el);
      await dragPast(name, el);
      expect(document.activeElement).toBe(name);
      expect(onChange).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeTruthy();
    });

    it("should end the edit when its option leaves the list", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other");
      fireEvent.change(search(), { target: { value: "Third" } });
      await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(1));
      expect(document.activeElement).toBe(search());
      fireEvent.change(search(), { target: { value: "" } });
      await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(3));
      expect(countEditors()).toBe(0);
      expect(onRename).not.toHaveBeenCalled();
      await userEvent.keyboard("{ArrowDown}{Enter}");
      await waitFor(() => expect(onChange).toHaveBeenCalled());
    });

    it.each(MENU_GESTURES)(
      "should go on with the edit after $title",
      async ({ act }) => {
        const name = await rename(option("Second Item"));
        await userEvent.keyboard("Other");
        await act(name);
        expect(screen.queryByRole("menu")).toBeNull();
        expect(document.activeElement).toBe(name);
        expect(onRename).not.toHaveBeenCalled();
        await userEvent.keyboard("{Enter}");
        await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      },
    );

    it("should save on the menu of another option and give the search the focus back", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other");
      await userEvent.click(option("Third Item"), { button: "right" });
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      await screen.findByRole("menu");
      await userEvent.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      expect(document.activeElement).toBe(search());
    });

    it("should save on a click elsewhere in the list", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other");
      await userEvent.click(search());
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      expect(document.activeElement).toBe(search());
      expect(screen.getByRole("dialog")).toBeTruthy();
    });

    it("should save on a click outside the list", async () => {
      await rename(option("Second Item"));
      await userEvent.keyboard("Other");
      await userEvent.click(document.body, { position: { x: 380, y: 580 } });
      await waitFor(() => expect(onRename).toHaveBeenCalledWith("Other"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("should fit the edit box to the name and keep the option in place", async () => {
      const el = option("Second Item");
      // The list takes its place and width after it opens.
      await rename(el);
      await userEvent.keyboard("{Escape}");
      const before = el.getBoundingClientRect();
      const text = screen.getByText("Second Item").getBoundingClientRect();
      const name = await rename(el);
      const box = name.getBoundingClientRect();
      expect(box.left).toBeCloseTo(text.left, 0);
      expect(box.top).toBeCloseTo(text.top, 0);
      expect(box.width).toBeLessThan(before.width);
      await userEvent.keyboard(
        "A name far wider than the option that holds it, by far",
      );
      expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(before.right);
      expect(el.getBoundingClientRect().height).toBe(before.height);
      expect(el.getBoundingClientRect().width).toBe(before.width);
    });
  });

  describe("a save that a modal confirms", () => {
    interface ConfirmedProps {
      /** Whether the list gets the new name after a save. */
      lands?: boolean;
    }

    const Confirmed = ({ lands = true }: ConfirmedProps): ReactElement => {
      const [entries, setEntries] = useState(TEST_DATA);
      const [settle, setSettle] = useState<{ saved: (ok: boolean) => void } | null>(
        null,
      );
      const answer = (ok: boolean) => () => {
        settle?.saved(ok);
        setSettle(null);
      };
      const { data, getItem, search } = List.useStaticData<string, TestEntry>({
        data: entries,
      });
      const save = async (name: string): Promise<boolean> => {
        const ok = await new Promise<boolean>((saved) => setSettle({ saved }));
        if (ok && lands)
          setEntries((prev) => prev.map((e) => (e.key === "2" ? { ...e, name } : e)));
        return ok;
      };
      return (
        <>
          <Select.Single<string, TestEntry>
            data={data}
            getItem={getItem}
            onSearch={search}
            resourceName="item"
            value="1"
            onChange={onChange}
            closeOnMenuItem
            menu={({ editName }) => (
              <Menu.Menu>
                <Menu.Item itemKey="rename" onClick={() => void editName?.(save)}>
                  Rename
                </Menu.Item>
              </Menu.Menu>
            )}
          >
            {item}
          </Select.Single>
          {settle != null && (
            <Dialog.Frame variant="modal" visible>
              <Dialog.Dialog>
                <Button.Button onClick={answer(true)}>Yes</Button.Button>
                <Button.Button onClick={answer(false)}>No</Button.Button>
              </Dialog.Dialog>
            </Dialog.Frame>
          )}
        </>
      );
    };

    it.each([
      { title: "on Yes", choice: "Yes", name: "Other" },
      { title: "on No", choice: "No", name: "Second Item" },
      {
        title: "when the new name never arrives",
        choice: "Yes",
        lands: false,
        name: "Second Item",
      },
    ])("should keep the list open $title", async ({ choice, lands, name }) => {
      await renderThemed(
        <Shortcut.Provider>
          <Confirmed lands={lands} />
        </Shortcut.Provider>,
      );
      await userEvent.click(screen.getByText("First Item"));
      const option = await screen.findByRole("option", { name: "Second Item" });
      await rename(option);
      await userEvent.keyboard("Other{Enter}");
      const confirm = await screen.findByText(choice);
      expect(option.textContent).toEqual("Other");
      await userEvent.click(confirm);
      await waitFor(() => expect(confirm.isConnected).toBe(false));
      await waitFor(() => expect(countEditors()).toBe(0));
      expect(option.isConnected).toBe(true);
      expect(option.textContent).toEqual(name);
      expect(document.activeElement).toBe(screen.getByRole("textbox"));
    });
  });

  describe("a chosen item of a multiple select", () => {
    it("should edit the name in its tag", async () => {
      render(<Multiple />, { wrapper: Shortcut.Provider });
      const { fontSize } = getComputedStyle(screen.getByText("Second Item"));
      const name = await rename(screen.getByText("Second Item"));
      expect(getComputedStyle(name).fontSize).toEqual(fontSize);
      expect(selected()).toEqual("Second Item");
      await userEvent.keyboard("Main  valve{Backspace} 2");
      expect(screen.queryByRole("dialog")).toBeNull();
      await userEvent.keyboard("{Enter}");
      await waitFor(() => expect(onRename).toHaveBeenCalledOnce());
      expect(onChange).not.toHaveBeenCalled();
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("should lift the tag under edit over the tags that cover it", async () => {
      await renderThemed(
        <Shortcut.Provider>
          <div style={{ display: "flex", width: 200 }}>
            <Multiple initial={["1", "2", "3"]} />
          </div>
        </Shortcut.Provider>,
      );
      const second = screen.getByText("Second Item");
      await waitFor(() => expect(second.closest("[data-stacked]")).not.toBeNull());
      const { left } = second.getBoundingClientRect();
      const name = await rename(screen.getByText("First Item"));
      expect(second.getBoundingClientRect().left).toBeCloseTo(left, 0);
      await userEvent.keyboard("A longer name");
      const box = name.getBoundingClientRect();
      const end = document.elementFromPoint(box.right - 2, box.top + box.height / 2);
      expect(end).toBe(name);
      const text = document.createRange();
      text.selectNodeContents(name);
      const { left: start, right: stop } = text.getBoundingClientRect();
      // WebKit scrolls the name by the width of its caret.
      expect(start).toBeGreaterThan(box.left - 2);
      expect(stop).toBeLessThan(box.right + 1);
      await userEvent.keyboard("{Escape}");
    });

    it("should keep the edit when the name outgrows a narrow field", async () => {
      await renderThemed(
        <Shortcut.Provider>
          <div style={{ display: "flex", width: 220 }}>
            <Multiple />
          </div>
        </Shortcut.Provider>,
      );
      const name = await rename(screen.getByText("Second Item"));
      // The group of tags fits a change of its text on the next frame.
      for (const word of ["A name", " far wider", " than the", " whole field"]) {
        await userEvent.keyboard(word);
        await scheduler.nextFrame();
        await scheduler.nextFrame();
      }
      expect(document.activeElement).toBe(name);
      expect(name.textContent.replaceAll("\u00a0", " ")).toEqual(
        "A name far wider than the whole field",
      );
      expect(onRename).not.toHaveBeenCalled();
      await userEvent.keyboard("{Escape}");
    });
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, type ReactNode, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Component } from "@/component";
import { List } from "@/list";
import { Menu } from "@/menu";
import { Select } from "@/select";
import { TEST_DATA, type TestEntry } from "@/select/testutil";
import { Shortcut } from "@/shortcut";
import { renderThemed } from "@/styletest";
import { disableActEnvironment } from "@/testutil";
import { Text } from "@/text";

disableActEnvironment();

type RenderMenu = NonNullable<Menu.ContextMenuProps["menu"]>;

const item = Component.renderProp((props: List.ItemProps<string>): ReactElement => {
  const entry = List.useItem<string, TestEntry>(props.itemKey);
  return (
    <Select.Item {...props}>
      <Text.Text el="span">{entry?.name}</Text.Text>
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
            await Promise.resolve();
            setEntries((prev) => prev.map((e) => (e.key === key ? { key, name } : e)));
            return true;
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

const Multiple = (): ReactElement => {
  const [value, setValue] = useState<string[]>(["1", "2"]);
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
  });
});

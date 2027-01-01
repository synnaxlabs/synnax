// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { commands, userEvent } from "vitest/browser";

import { Button } from "@/button";
import { Icon } from "@/icon";
import { List } from "@/list";
import { Menu } from "@/menu";
import { computed, height, renderThemed, resolve } from "@/styletest";
import { Tree } from "@/tree";

const NODES: Tree.Node[] = [
  { key: "parent", children: [{ key: "child", children: [{ key: "grandchild" }] }] },
  { key: "sibling" },
];

const getItem = List.createGetItem(
  (key: string) => ({ key, name: key }),
  (keys: string[]) => keys.map((key) => ({ key, name: key })),
);

interface ComponentProps {
  selected?: string[];
  useMargin?: boolean;
  onDoubleClick?: (key: string) => void;
}

const Component = ({
  selected,
  useMargin,
  onDoubleClick,
}: ComponentProps): ReactElement => {
  const props = Tree.use({
    nodes: NODES,
    initialExpanded: ["parent", "child"],
    selected,
  });
  return (
    <Tree.Tree {...props} getItem={getItem}>
      {({ key, ...rest }) => (
        <Tree.Item
          key={key}
          {...rest}
          useMargin={useMargin}
          onDoubleClick={() => onDoubleClick?.(key)}
        >
          {key}
        </Tree.Item>
      )}
    </Tree.Tree>
  );
};

const LEVEL_NODES: Tree.Node[] = [{ key: "p" }, { key: "small" }];

const LevelComponent = (): ReactElement => {
  const props = Tree.use({ nodes: LEVEL_NODES });
  return (
    <Tree.Tree {...props} getItem={getItem}>
      {({ key, ...rest }) => (
        <Tree.Item key={key} {...rest} level={key === "small" ? "small" : "p"}>
          <Icon.Add />
          {key}
        </Tree.Item>
      )}
    </Tree.Tree>
  );
};

const CARET_NODES: Tree.Node[] = [
  { key: "p", children: [{ key: "a" }] },
  { key: "small", children: [{ key: "b" }] },
];

const CaretComponent = (): ReactElement => {
  const props = Tree.use({ nodes: CARET_NODES });
  return (
    <Tree.Tree {...props} getItem={getItem}>
      {({ key, ...rest }) => (
        <Tree.Item key={key} {...rest} level={key === "small" ? "small" : "p"}>
          {key}
        </Tree.Item>
      )}
    </Tree.Tree>
  );
};

const BUTTON_NODES: Tree.Node[] = [{ key: "row" }];

const ButtonComponent = (): ReactElement => {
  const props = Tree.use({ nodes: BUTTON_NODES });
  return (
    <>
      <Tree.Tree {...props} getItem={getItem}>
        {({ key, ...rest }) => (
          <Tree.Item key={key} {...rest}>
            <Icon.Add id="row-icon" />
            {key}
            <Button.Button size="tiny" variant="text">
              <Icon.Add id="nested-icon" />
            </Button.Button>
          </Tree.Item>
        )}
      </Tree.Tree>
      <Button.Button size="tiny" variant="text">
        <Icon.Add id="outside-icon" />
      </Button.Button>
    </>
  );
};

interface KeyedItemProps extends Tree.ItemProps<string> {
  field: boolean;
}

const KeyedItem = ({ itemKey, field, ...rest }: KeyedItemProps): ReactElement => {
  const keyed = Tree.useKeyed(itemKey);
  return (
    <Tree.Item {...rest} itemKey={itemKey}>
      {keyed ? `${itemKey} keyed` : itemKey}
      {field && <input aria-label="Field" />}
    </Tree.Item>
  );
};

const KeyedComponent = ({ field = false }: { field?: boolean }): ReactElement => {
  const props = Tree.use({ nodes: NODES, initialExpanded: ["parent", "child"] });
  return (
    <>
      <Tree.Tree {...props} getItem={getItem}>
        {({ key, ...rest }) => (
          <KeyedItem key={key} {...rest} field={field && key === "sibling"} />
        )}
      </Tree.Tree>
      <Button.Button>Outside</Button.Button>
    </>
  );
};

const renderTree = async (): Promise<(key: string) => DOMRect> => {
  const { getByText } = await renderThemed(<Component />);
  return (key) => {
    const row = getByText(key, { exact: true }).element();
    const text = Array.from(row.childNodes).find(
      (node) => node.nodeType === Node.TEXT_NODE,
    )!;
    const range = document.createRange();
    range.selectNode(text);
    return range.getBoundingClientRect();
  };
};

describe("Tree", () => {
  it("should indent a child's text past its parent's text", async () => {
    const rect = await renderTree();
    expect(rect("child").left).toBeGreaterThan(rect("parent").left);
  });

  it("should line up a leaf's text with its parent's text", async () => {
    const rect = await renderTree();
    expect(rect("grandchild").left).toBe(rect("child").left);
  });

  it("should stack rows at one pitch without gaps or overlaps", async () => {
    await renderTree();
    const rows = ["parent", "child", "grandchild", "sibling"].map((key) =>
      document.getElementById(key)!.getBoundingClientRect(),
    );
    for (let i = 1; i < rows.length; i++) {
      expect(mustAt(rows, i).height).toBe(mustAt(rows, 0).height);
      expect(mustAt(rows, i).top).toBe(mustAt(rows, i - 1).bottom);
    }
  });

  it("should size an item's icons by its text level", async () => {
    await renderThemed(<LevelComponent />);
    const icon = (key: string): number =>
      height(document.getElementById(key)!.querySelector(".lyra-icon")!);
    expect(icon("small")).toBeLessThan(icon("p"));
    expect(`${icon("small")}px`).toBe(resolve("var(--pluto-small-size)", "font-size"));
  });

  it("should let a button in a row size its own icon", async () => {
    await renderThemed(<ButtonComponent />);
    const icon = (id: string): number => height(document.getElementById(id)!);
    expect(icon("nested-icon")).toBe(icon("outside-icon"));
    expect(icon("row-icon")).toBeGreaterThan(icon("nested-icon"));
  });

  it("should keep the caret at one size and color at every text level", async () => {
    await renderThemed(<CaretComponent />);
    const caretOf = (key: string): Element =>
      document.getElementById(key)!.querySelector(".lyra-caret-disclosure")!;
    const p = caretOf("p");
    const small = caretOf("small");
    expect(computed(small, "width")).toBe(computed(p, "width"));
    for (const caret of [p, small])
      expect(computed(caret, "color")).toBe(resolve("var(--pluto-gray-l9)"));
  });

  describe("rules", () => {
    const row = (key: string): HTMLElement => document.getElementById(key)!;
    const caretCenter = (key: string): number => {
      const caret = row(key).querySelector(".lyra-tree__expansion-indicator")!;
      const { left, width } = caret.getBoundingClientRect();
      return left + width / 2;
    };
    const rules = (key: string): HTMLElement =>
      row(key).querySelector(".lyra-tree-rules")!;
    // Where the first line of an item starts, and where its last step ends.
    const span = (key: string): { first: number; end: number } => {
      const { left, right } = rules(key).getBoundingClientRect();
      const start = resolve(
        `calc(${computed(rules(key), "--pluto-tree-rules-center")} - 0.5px)`,
        "width",
      );
      return { first: left + parseFloat(start), end: right };
    };

    it("should draw one line under the caret of each ancestor", async () => {
      await renderThemed(<Component />);
      expect(rules("parent")).toBeNull();
      const grandchild = span("grandchild");
      expect(grandchild.first + 0.5).toBeCloseTo(caretCenter("parent"), 1);
      expect(grandchild.end).toBeGreaterThan(caretCenter("child") - 1);
      expect(span("child").end).toBeLessThan(caretCenter("child"));
    });

    it("should draw the lines at the same place for items with a margin", async () => {
      await renderThemed(<Component useMargin />);
      expect(span("grandchild").first + 0.5).toBeCloseTo(caretCenter("parent"), 1);
    });

    it("should show the lines only while the pointer is in the tree", async () => {
      const { container } = await renderThemed(<Component />);
      expect(computed(rules("grandchild"), "opacity")).toBe("0");
      await userEvent.hover(container.querySelector(".lyra-tree")!);
      expect(computed(rules("grandchild"), "opacity")).toBe("1");
    });

    it("should show the lines while the keyboard focus is in the tree", async () => {
      await renderThemed(<Component />);
      await userEvent.tab();
      expect(computed(rules("grandchild"), "opacity")).toBe("1");
    });
  });
});

const MANY_NODES: Tree.Node[] = Array.from({ length: 200 }, (_, i) => ({
  key: `node-${i}`,
}));

const ManyComponent = ({ virtual }: { virtual?: boolean }): ReactElement => {
  const props = Tree.use({ nodes: MANY_NODES });
  return (
    <div style={{ height: 200 }}>
      <Tree.Tree {...props} getItem={getItem} virtual={virtual}>
        {({ key, ...rest }) => (
          <Tree.Item key={key} {...rest}>
            {key}
          </Tree.Item>
        )}
      </Tree.Tree>
    </div>
  );
};

interface MenuComponentProps {
  onChange: (key: string) => void;
}

const MenuComponent = ({ onChange }: MenuComponentProps): ReactElement => {
  const props = Tree.use({ nodes: NODES });
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      {...ctx}
      menu={({ keys }) => (
        <Menu.Menu onChange={onChange}>
          <Menu.Item itemKey="open">Open {keys.join(",")}</Menu.Item>
        </Menu.Menu>
      )}
    >
      <Tree.Tree {...props} getItem={getItem} onContextMenu={ctx.open}>
        {({ key, ...rest }) => (
          <Tree.Item key={key} {...rest}>
            {key}
          </Tree.Item>
        )}
      </Tree.Tree>
    </Menu.ContextMenu>
  );
};

describe("Tree keys", () => {
  const tree = (): HTMLElement => document.querySelector(".lyra-tree")!;
  const selected = (key: string): boolean =>
    document.getElementById(key)!.getAttribute("aria-selected") === "true";
  const ring = (key: string): CSSStyleDeclaration =>
    getComputedStyle(document.getElementById(key)!, "::before");

  it("should move the selection with the arrow keys after a click", async () => {
    const { getByText } = await renderThemed(<Component />);
    await userEvent.click(getByText("sibling", { exact: true }));
    expect(document.activeElement).toBe(tree());
    expect(ring("sibling").borderTopStyle).toBe("none");
    await userEvent.keyboard("{ArrowUp}");
    await expect.poll(() => selected("grandchild")).toBe(true);
    expect(selected("sibling")).toBe(false);
  });

  it("should bring the selection into view", async () => {
    await renderThemed(<ManyComponent />);
    await userEvent.click(document.getElementById("node-0")!);
    await userEvent.keyboard("{End}");
    await expect.poll(() => document.getElementById("node-199")).not.toBeNull();
    const last = document.getElementById("node-199")!;
    await expect
      .poll(() => last.getBoundingClientRect().bottom)
      .toBeLessThanOrEqual(tree().getBoundingClientRect().bottom);
    expect(selected("node-199")).toBe(true);
  });

  describe("tree that mounts every item", () => {
    afterEach(async () => {
      vi.restoreAllMocks();
      await commands.emulateReducedMotion(false);
    });

    it("should scroll the selection into view at once under Reduce motion", async () => {
      await commands.emulateReducedMotion(true);
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      await renderThemed(<ManyComponent virtual={false} />);
      await userEvent.click(document.getElementById("node-0")!);
      await userEvent.keyboard("{End}");
      await expect.poll(() => selected("node-199")).toBe(true);
      const last = document.getElementById("node-199")!;
      expect(last.getBoundingClientRect().bottom).toBeLessThanOrEqual(
        tree().getBoundingClientRect().bottom,
      );
      expect(scroll).toHaveBeenLastCalledWith(
        expect.objectContaining({ behavior: "instant" }),
      );
    });

    it("should scroll the selection into view smoothly", async () => {
      const scroll = vi.spyOn(Element.prototype, "scrollIntoView");
      await renderThemed(<ManyComponent virtual={false} />);
      await userEvent.click(document.getElementById("node-0")!);
      await userEvent.keyboard("{End}");
      await expect.poll(() => selected("node-199")).toBe(true);
      expect(scroll).toHaveBeenLastCalledWith(
        expect.objectContaining({ behavior: "smooth" }),
      );
    });
  });

  it("should ring the tree when it takes keyboard focus with nothing selected", async () => {
    await renderThemed(<Component />);
    await userEvent.tab();
    const style = getComputedStyle(tree());
    expect(style.outlineStyle).toBe("solid");
    expect(style.outlineColor).toBe(resolve("var(--pluto-primary-z)"));
  });

  it("should ring the selection while the tree has keyboard focus", async () => {
    await renderThemed(<Component />);
    await userEvent.tab();
    expect(document.activeElement).toBe(tree());
    await userEvent.keyboard("{ArrowDown}");
    const item = ring("parent");
    await expect.poll(() => item.borderTopStyle).toBe("solid");
    expect(item.borderTopColor).toBe(resolve("var(--pluto-primary-z)"));
    expect(getComputedStyle(tree()).outlineStyle).toBe("none");
  });

  it("should ring a run of contiguous selected items as one box", async () => {
    await renderThemed(<Component selected={["parent", "child", "grandchild"]} />);
    await userEvent.tab();
    const first = ring("parent");
    const middle = ring("child");
    const last = ring("grandchild");
    await expect.poll(() => first.borderLeftStyle).toBe("solid");
    const side = parseFloat(first.borderLeftWidth);
    expect(side).toBeGreaterThan(0);
    expect(parseFloat(middle.borderLeftWidth)).toBe(side);
    expect(parseFloat(first.borderTopWidth)).toBe(side);
    expect(parseFloat(last.borderBottomWidth)).toBe(side);
    expect(parseFloat(first.borderBottomWidth)).toBe(0);
    expect(parseFloat(middle.borderTopWidth)).toBe(0);
    expect(parseFloat(middle.borderBottomWidth)).toBe(0);
    expect(parseFloat(last.borderTopWidth)).toBe(0);
    expect(ring("sibling").borderTopStyle).toBe("none");
  });

  it("should open one context menu of the selection from either menu key", async () => {
    const onChange = vi.fn();
    await renderThemed(<MenuComponent onChange={onChange} />);
    await userEvent.click(document.getElementById("sibling")!);
    await userEvent.keyboard("{Shift>}{F10}{/Shift}");
    await expect.poll(() => document.querySelectorAll('[role="menu"]').length).toBe(1);
    const item = document.querySelector<HTMLElement>('[role="menuitem"]')!;
    expect(item.textContent).toBe("Open sibling");
    await userEvent.keyboard("{ArrowDown}");
    await expect.poll(() => document.activeElement).toBe(item);
    await userEvent.keyboard("{Enter}");
    await expect.poll(() => onChange.mock.calls.length).toBe(1);
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(document.activeElement).toBe(tree());
    await userEvent.keyboard("{ContextMenu}");
    await expect.poll(() => document.querySelectorAll('[role="menu"]').length).toBe(1);
    expect(document.querySelector('[role="menuitem"]')?.textContent).toBe(
      "Open sibling",
    );
  });

  it("should open the selection on Enter as a double-click does", async () => {
    const onDoubleClick = vi.fn();
    const { getByText } = await renderThemed(
      <Component onDoubleClick={onDoubleClick} />,
    );
    await userEvent.click(getByText("sibling", { exact: true }));
    await userEvent.keyboard("{ArrowUp}");
    await expect.poll(() => selected("grandchild")).toBe(true);
    await userEvent.keyboard("{Enter}");
    expect(onDoubleClick).toHaveBeenCalledExactlyOnceWith("grandchild");
  });

  describe("useKeyed", () => {
    const keyed = (): string[] =>
      Array.from(document.querySelectorAll("[role=treeitem]"))
        .map((el) => el.textContent ?? "")
        .filter((text) => text.endsWith(" keyed"));

    it("should report the item that the keys move to, and no item a click selects", async () => {
      const { getByText } = await renderThemed(<KeyedComponent />);
      await userEvent.click(getByText("sibling", { exact: true }));
      expect(keyed()).toEqual([]);
      await userEvent.keyboard("{ArrowUp}");
      await expect.poll(keyed).toEqual(["grandchild keyed"]);
      await userEvent.click(getByText("parent", { exact: true }));
      await expect.poll(keyed).toEqual([]);
    });

    it("should report the selection when a Tab moves focus into the tree", async () => {
      const { getByText } = await renderThemed(<KeyedComponent />);
      await userEvent.click(getByText("child", { exact: true }));
      await userEvent.click(getByText("Outside"));
      await userEvent.tab({ shift: true });
      expect(document.activeElement).toBe(tree());
      await expect.poll(keyed).toEqual(["child keyed"]);
    });

    it("should stop reporting the item when focus leaves the tree", async () => {
      const { getByText } = await renderThemed(<KeyedComponent />);
      await userEvent.click(getByText("sibling", { exact: true }));
      await userEvent.keyboard("{ArrowUp}");
      await expect.poll(keyed).toEqual(["grandchild keyed"]);
      tree().blur();
      await expect.poll(keyed).toEqual([]);
    });

    it("should report no item for a key that does not move the selection", async () => {
      const { getByText } = await renderThemed(<KeyedComponent />);
      await userEvent.click(getByText("sibling", { exact: true }));
      await userEvent.keyboard("a");
      expect(keyed()).toEqual([]);
      await userEvent.keyboard("{ArrowUp}");
      await expect.poll(keyed).toEqual(["grandchild keyed"]);
    });

    it("should report no item for keys typed into a field inside it", async () => {
      const { getByRole } = await renderThemed(<KeyedComponent field />);
      await userEvent.click(getByRole("textbox", { name: "Field" }));
      await userEvent.keyboard("{ArrowUp}");
      expect(selected("sibling")).toBe(true);
      expect(keyed()).toEqual([]);
    });

    it("should report no item while several are selected", async () => {
      const { getByText } = await renderThemed(<KeyedComponent />);
      await userEvent.click(getByText("sibling", { exact: true }));
      await userEvent.click(getByText("parent", { exact: true }), {
        modifiers: ["Shift"],
      });
      await expect.poll(() => selected("child")).toBe(true);
      await userEvent.keyboard("{Shift}");
      expect(selected("sibling")).toBe(true);
      expect(keyed()).toEqual([]);
    });
  });
});

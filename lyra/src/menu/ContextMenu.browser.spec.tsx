// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Dialog } from "@/dialog";
import { List } from "@/list";
import { Menu } from "@/menu";
import { Portal } from "@/portal";
import { Select } from "@/select";
import { Shortcut } from "@/shortcut";
import { Triggers } from "@/triggers";

const TestMenu = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="action1">Action 1</Menu.Item>
          <Menu.Item itemKey="action2">Action 2</Menu.Item>
        </Menu.Menu>
      )}
      {...ctx}
    >
      <div id="target-1" className="lyra-context-target" onContextMenu={ctx.open}>
        Right click me
      </div>
    </Menu.ContextMenu>
  );
};

const StampMenu = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="action1">Action 1</Menu.Item>
        </Menu.Menu>
      )}
      {...ctx}
    >
      <div>
        <div
          id="row-1"
          className={`${Menu.CONTEXT_TARGET} ${Menu.CONTEXT_SELECTED}`}
          onContextMenu={ctx.open}
        >
          Row 1
        </div>
        <div
          id="row-2"
          className={`${Menu.CONTEXT_TARGET} ${Menu.CONTEXT_SELECTED}`}
          onContextMenu={ctx.open}
        >
          Row 2
        </div>
        <div id="row-3" className={Menu.CONTEXT_TARGET} onContextMenu={ctx.open}>
          Row 3
        </div>
        <div id="row-4" className={Menu.CONTEXT_TARGET} onContextMenu={ctx.open}>
          Row 4
        </div>
      </div>
    </Menu.ContextMenu>
  );
};

const stamped = (text: string): boolean =>
  screen.getByText(text).hasAttribute(Menu.CONTEXT_OPEN_ATTRIBUTE);

const KeyMenu = ({ onKeys }: { onKeys: (keys: string[]) => void }): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu menu={({ keys }) => <>{onKeys(keys)}</>} {...ctx}>
      <div
        id="dom-id"
        data-menu-key="semantic-key"
        className="lyra-context-target"
        onContextMenu={ctx.open}
      >
        Right click me
      </div>
    </Menu.ContextMenu>
  );
};

const TargetMenu = ({
  onTarget,
}: {
  onTarget: (target: HTMLElement | null) => void;
}): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu menu={({ target }) => <>{onTarget(target)}</>} {...ctx}>
      <div className={Menu.CONTEXT_TARGET} onContextMenu={ctx.open}>
        <span>Right click me</span>
      </div>
      <button onClick={() => ctx.open({ x: 10, y: 10 })}>Open at a point</button>
    </Menu.ContextMenu>
  );
};

const FocusMenu = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="action1">Action 1</Menu.Item>
          <Menu.Item itemKey="action2" disabled>
            Action 2
          </Menu.Item>
          <Menu.Item
            itemKey="action3"
            onClick={() => document.getElementById("field")?.focus()}
          >
            Action 3
          </Menu.Item>
        </Menu.Menu>
      )}
      {...ctx}
    >
      <button onContextMenu={ctx.open}>Opener</button>
      <input id="field" aria-label="field" />
    </Menu.ContextMenu>
  );
};

const ChooseMenu = ({
  onChoose,
}: {
  onChoose: (focused: Element | null) => void;
}): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="edit" onClick={() => onChoose(document.activeElement)}>
            Edit
          </Menu.Item>
          <Menu.Sub itemKey="move" textValue="Move">
            <Menu.SubTrigger>Move</Menu.SubTrigger>
            <Menu.Dialog aria-label="Move">
              <Menu.Menu>
                <Menu.Item
                  itemKey="up"
                  onClick={() => onChoose(document.activeElement)}
                >
                  Up
                </Menu.Item>
              </Menu.Menu>
            </Menu.Dialog>
          </Menu.Sub>
        </Menu.Menu>
      )}
      {...ctx}
    >
      <button onContextMenu={ctx.open}>Opener</button>
    </Menu.ContextMenu>
  );
};

const ListMenu = ({ onChange }: { onChange: (key: string) => void }): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="rename">Rename</Menu.Item>
        </Menu.Menu>
      )}
      {...ctx}
    >
      <Select.Frame
        data={["alpha", "bravo"]}
        onChange={onChange}
        initialHover={0}
        enableTriggers
      >
        <List.Scroll>
          <Select.Items<string>>
            {({ key, ...rest }) => (
              <Select.Item key={key} {...rest} onContextMenu={ctx.open}>
                {rest.itemKey}
              </Select.Item>
            )}
          </Select.Items>
        </List.Scroll>
      </Select.Frame>
    </Menu.ContextMenu>
  );
};

describe("ContextMenu", () => {
  it("should not display the menu by default", () => {
    render(<TestMenu />);
    expect(screen.queryByText("Action 1")).toBeNull();
  });

  it("should key a context target by its data-menu-key over its id", () => {
    let captured: string[] = [];
    render(<KeyMenu onKeys={(keys) => (captured = keys)} />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(captured).toEqual(["semantic-key"]);
  });

  it("should give the menu the context target it opened over", () => {
    let captured: HTMLElement | null = null;
    render(
      <TargetMenu
        onTarget={(target) => {
          captured = target;
        }}
      />,
    );
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(captured).toBe(screen.getByText("Right click me").parentElement);
  });

  it("should give the menu no target when it opens at a point", () => {
    let captured: HTMLElement | null | undefined;
    render(
      <TargetMenu
        onTarget={(target) => {
          captured = target;
        }}
      />,
    );
    act(() => screen.getByText("Open at a point").click());
    expect(captured).toBeNull();
  });

  it("should display the menu on context menu event", () => {
    render(<TestMenu />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByText("Action 1")).toBeTruthy();
    expect(screen.getByText("Action 2")).toBeTruthy();
  });

  it("should show the menu in the top layer", () => {
    render(<TestMenu />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByRole("menu").matches(":popover-open")).toBe(true);
  });

  it("should show the menu over the modal it opens in", () => {
    render(
      <Shortcut.Provider>
        <Triggers.Provider>
          <Dialog.Frame variant="modal" visible>
            <Dialog.Dialog>
              <TestMenu />
            </Dialog.Dialog>
          </Dialog.Frame>
        </Triggers.Provider>
      </Shortcut.Provider>,
    );
    fireEvent.contextMenu(screen.getByText("Right click me"));
    const item = screen.getByText("Action 1").getBoundingClientRect();
    const hit = document.elementFromPoint(
      item.left + item.width / 2,
      item.top + item.height / 2,
    );
    expect(screen.getByRole("menu").contains(hit)).toBe(true);
  });

  it("should portal the menu into the document body by default", () => {
    render(<TestMenu />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByRole("menu").parentElement).toBe(document.body);
  });

  it("should portal the menu into a Portal.Target", () => {
    const target = document.createElement("div");
    document.body.appendChild(target);
    render(
      <Portal.Target element={target}>
        <TestMenu />
      </Portal.Target>,
    );
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByRole("menu").parentElement).toBe(target);
    target.remove();
  });

  it("should close the menu when clicking a menu item", () => {
    render(<TestMenu />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByText("Action 1")).toBeTruthy();
    fireEvent.click(screen.getByText("Action 1"));
    expect(screen.queryByText("Action 1")).toBeNull();
  });

  it("should not open an outer context menu from a right click inside the menu", () => {
    const outer = vi.fn();
    render(
      <div onContextMenu={outer}>
        <TestMenu />
      </div>,
    );
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(fireEvent.contextMenu(screen.getByText("Action 1"))).toBe(false);
    expect(outer).not.toHaveBeenCalled();
    expect(screen.getByText("Action 1")).toBeTruthy();
  });

  it("should keep the menu visible after a window resize", () => {
    render(<TestMenu />);
    fireEvent.contextMenu(screen.getByText("Right click me"));
    expect(screen.getByText("Action 1")).toBeTruthy();
    act(() => {
      fireEvent(window, new Event("resize"));
    });
    expect(screen.getByText("Action 1")).toBeTruthy();
    expect(screen.getByText("Action 2")).toBeTruthy();
  });

  describe("keyboard", () => {
    const open = (): HTMLElement => {
      render(
        <Shortcut.Provider>
          <Triggers.Provider>
            <FocusMenu />
          </Triggers.Provider>
        </Shortcut.Provider>,
      );
      const opener = screen.getByText("Opener");
      opener.focus();
      fireEvent.contextMenu(opener);
      return opener;
    };
    const focused = () => document.activeElement?.textContent;
    const press = (key: string, init?: KeyboardEventInit) => {
      if (document.activeElement == null) throw new Error("nothing has focus");
      fireEvent.keyDown(document.activeElement, { key, code: key, ...init });
    };

    it("should keep its keys from a list behind it", () => {
      const onChange = vi.fn();
      render(
        <Shortcut.Provider>
          <Triggers.Provider>
            <ListMenu onChange={onChange} />
          </Triggers.Provider>
        </Shortcut.Provider>,
      );
      fireEvent.contextMenu(screen.getByText("bravo"));
      press("ArrowDown");
      expect(focused()).toBe("Rename");
      press("Enter");
      expect(onChange).not.toHaveBeenCalled();
      act(() => {
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      });
      fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
      expect(onChange).toHaveBeenCalledExactlyOnceWith("alpha", expect.anything());
    });

    it("should take the focus on open and give it back on Escape", () => {
      const opener = open();
      expect(document.activeElement).toBe(screen.getByRole("menu"));
      act(() => {
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      });
      expect(document.activeElement).toBe(opener);
    });

    it("should move the focus through the enabled items, wrapping at the ends", () => {
      open();
      press("ArrowDown");
      expect(focused()).toBe("Action 1");
      press("ArrowDown");
      expect(focused()).toBe("Action 3");
      press("ArrowDown");
      expect(focused()).toBe("Action 1");
      press("ArrowUp");
      expect(focused()).toBe("Action 3");
      press("Home");
      expect(focused()).toBe("Action 1");
      press("End");
      expect(focused()).toBe("Action 3");
    });

    it("should stop a held key at the last item", () => {
      open();
      press("ArrowDown");
      press("ArrowDown", { repeat: true });
      press("ArrowDown", { repeat: true });
      expect(focused()).toBe("Action 3");
    });

    it("should leave the focus where an item moved it", () => {
      open();
      fireEvent.click(screen.getByText("Action 3"));
      expect(document.activeElement).toBe(screen.getByLabelText("field"));
    });

    it("should give the focus back after an item click", () => {
      const opener = open();
      press("ArrowDown");
      fireEvent.click(screen.getByText("Action 1"));
      expect(screen.queryByRole("menu")).toBeNull();
      expect(document.activeElement).toBe(opener);
    });
  });

  describe("choosing an item", () => {
    const open = (onChoose: (focused: Element | null) => void): HTMLElement => {
      render(
        <Shortcut.Provider>
          <Triggers.Provider>
            <ChooseMenu onChoose={onChoose} />
          </Triggers.Provider>
        </Shortcut.Provider>,
      );
      const opener = screen.getByText("Opener");
      opener.focus();
      fireEvent.contextMenu(opener);
      return opener;
    };

    it("should give the focus back before the item acts", () => {
      const onChoose = vi.fn();
      const opener = open(onChoose);
      fireEvent.click(screen.getByText("Edit"));
      expect(onChoose).toHaveBeenCalledExactlyOnceWith(opener);
      expect(screen.queryByRole("menu")).toBeNull();
    });

    it("should give the focus back before an item of a submenu acts", () => {
      const onChoose = vi.fn();
      const opener = open(onChoose);
      fireEvent.click(screen.getByText("Move"));
      fireEvent.click(screen.getByText("Up"));
      expect(onChoose).toHaveBeenCalledExactlyOnceWith(opener);
    });

    it("should keep the menu and its focus on a click that opens a submenu", () => {
      const opener = open(vi.fn());
      fireEvent.click(screen.getByText("Move"));
      expect(screen.getByRole("menu")).toBeTruthy();
      expect(document.activeElement).not.toBe(opener);
    });
  });

  describe("open target stamping", () => {
    it("should stamp the clicked target while the menu is open", () => {
      render(<StampMenu />);
      fireEvent.contextMenu(screen.getByText("Row 3"));
      expect(stamped("Row 3")).toBe(true);
      expect(stamped("Row 1")).toBe(false);
    });

    it("should stamp only the clicked target even when it is selected", () => {
      render(<StampMenu />);
      fireEvent.contextMenu(screen.getByText("Row 1"));
      expect(stamped("Row 1")).toBe(true);
      expect(stamped("Row 2")).toBe(false);
      expect(stamped("Row 3")).toBe(false);
    });

    it("should remove the stamp when the menu closes", () => {
      render(<StampMenu />);
      fireEvent.contextMenu(screen.getByText("Row 3"));
      fireEvent.click(screen.getByText("Action 1"));
      expect(stamped("Row 3")).toBe(false);
    });

    it("should move the stamp when another target is right clicked", () => {
      render(<StampMenu />);
      fireEvent.contextMenu(screen.getByText("Row 3"));
      fireEvent.contextMenu(screen.getByText("Row 4"));
      expect(stamped("Row 3")).toBe(false);
      expect(stamped("Row 4")).toBe(true);
    });

    it("should remove the stamp when Escape closes the menu", () => {
      render(
        <Shortcut.Provider>
          <Triggers.Provider>
            <StampMenu />
          </Triggers.Provider>
        </Shortcut.Provider>,
      );
      fireEvent.contextMenu(screen.getByText("Row 3"));
      expect(stamped("Row 3")).toBe(true);
      act(() => {
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      });
      expect(screen.queryByText("Action 1")).toBeNull();
      expect(stamped("Row 3")).toBe(false);
    });

    it("should not stamp a fallback element that is not a context target", () => {
      render(<TestMenu />);
      const el = screen.getByText("Right click me");
      fireEvent.contextMenu(el);
      expect(screen.getByText("Action 1")).toBeTruthy();
      expect(el.hasAttribute(Menu.CONTEXT_OPEN_ATTRIBUTE)).toBe(false);
    });
  });
});

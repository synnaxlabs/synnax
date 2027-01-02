// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Menu } from "@/menu";
import { renderThemed, selectedByTripleClick, withBodySelectionOff } from "@/styletest";
import { Text } from "@/text";

const ID = "editable";
const LONG_NAME = "A name far wider than the box that holds it";

const Field = (): ReactElement => {
  const [value, setValue] = useState("Name");
  return (
    <div style={{ width: "8rem" }}>
      <Text.Editable id={ID} value={value} overflow="fade" onChange={setValue} />
      <button>Elsewhere</button>
    </div>
  );
};

interface Decision {
  promise: Promise<boolean>;
  resolve: (ok: boolean) => void;
  reject: (err: Error) => void;
}

const createDecision = (): Decision => {
  let resolve!: (ok: boolean) => void;
  let reject!: (err: Error) => void;
  const promise = new Promise<boolean>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
};

/** Renders a field whose handler decides on each commit later, and starts an edit. */
const renderDeciding = async (decision: Decision): Promise<HTMLElement> => {
  const { container } = await renderThemed(
    <Text.Editable id={ID} value="Name" onChange={() => decision.promise} />,
  );
  const el = container.querySelector(`#${ID}`) as HTMLElement;
  await userEvent.dblClick(el);
  await expect.poll(() => document.activeElement).toBe(el);
  return el;
};

const nextFrame = (): Promise<number> =>
  new Promise((resolve) => requestAnimationFrame(resolve));

// Firefox scrolls to the caret in the frame after a key.
const typeAndScroll = async (text: string): Promise<void> => {
  await userEvent.keyboard(text);
  await nextFrame();
  await nextFrame();
};

const typeLongName = async (el: Element): Promise<void> => {
  // Text.edit sets contenteditable before the field takes focus and selects its text.
  await expect.poll(() => document.activeElement).toBe(el);
  await typeAndScroll(LONG_NAME);
  expect(el.scrollLeft).toBeGreaterThan(0);
};

const ItemWithMenu = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu {...ctx} menu={() => <Menu.Item itemKey="open">Open</Menu.Item>}>
      <div onContextMenu={ctx.open}>
        <Field />
      </div>
    </Menu.ContextMenu>
  );
};

describe("Editable", () => {
  describe("in an item with a context menu", () => {
    const menu = (): Element | null => document.querySelector('[role="menu"]');

    it("should open the menu of the item on a right click at rest", async () => {
      const { getByText } = await renderThemed(<ItemWithMenu />);
      await userEvent.click(getByText("Name"), { button: "right" });
      await expect.poll(menu).not.toBeNull();
    });

    it("should go on with the edit after a right click in the name", async () => {
      const { getByText } = await renderThemed(<ItemWithMenu />);
      const el = getByText("Name").element();
      await userEvent.dblClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("Oth");
      await userEvent.click(el, { button: "right" });
      expect(menu()).toBeNull();
      expect(document.activeElement).toBe(el);
    });

    it("should go on with the edit after the Menu key", async () => {
      const { getByText } = await renderThemed(<ItemWithMenu />);
      const el = getByText("Name").element();
      await userEvent.dblClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("Oth{ContextMenu}er{Enter}");
      await expect.poll(() => el.textContent).toBe("Other");
      expect(menu()).toBeNull();
    });
  });

  describe("under a body with selection off", () => {
    it("should not let a user select a name at rest", async () => {
      const { getByText } = await renderThemed(
        <Text.Editable
          id={ID}
          value="Name"
          allowDoubleClick={false}
          onChange={() => {}}
        />,
      );
      expect(await selectedByTripleClick(getByText("Name").element())).toBe("");
    });

    it("should replace the name with what a user types", async () => {
      const { getByText } = await renderThemed(<Field />);
      const el = getByText("Name").element();
      await withBodySelectionOff(async () => {
        await userEvent.dblClick(el);
        await expect.poll(() => document.activeElement).toBe(el);
        await userEvent.keyboard("Renamed{Enter}");
      });
      await expect.poll(() => el.textContent).toBe("Renamed");
    });
  });

  describe("an edit that a key starts", () => {
    it("should take the focus before the next key", async () => {
      const { getByText } = await renderThemed(<Field />);
      const el = getByText("Name").element();
      document.addEventListener("keydown", () => Text.edit(ID), { once: true });
      document.body.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true }));
      // The browser runs the microtasks of a key press before it sends the next one.
      await Promise.resolve();
      expect(document.activeElement).toBe(el);
      expect(window.getSelection()?.toString()).toBe("Name");
    });
  });

  describe("a cut name", () => {
    it("should scroll back to its start when Enter commits", async () => {
      const { getByText } = await renderThemed(<Field />);
      const el = getByText("Name").element();
      await userEvent.dblClick(el);
      await typeLongName(el);
      await userEvent.keyboard("{Enter}");
      await expect.poll(() => el.textContent).toBe(LONG_NAME);
      expect(el.scrollLeft).toBe(0);
    });

    it("should scroll back to its start when a blur commits", async () => {
      const { getByText, getByRole } = await renderThemed(<Field />);
      const el = getByText("Name").element();
      await userEvent.dblClick(el);
      await typeLongName(el);
      await userEvent.click(getByRole("button", { name: "Elsewhere" }));
      await expect.poll(() => el.textContent).toBe(LONG_NAME);
      expect(el.scrollLeft).toBe(0);
    });

    it("should scroll back to its start when an edit from elsewhere ends", async () => {
      const { getByText } = await renderThemed(<Field />);
      const el = getByText("Name").element();
      Text.edit(ID);
      await typeLongName(el);
      await userEvent.keyboard("{Enter}");
      await expect.poll(() => el.textContent).toBe(LONG_NAME);
      expect(el.scrollLeft).toBe(0);
    });
  });

  describe("a parent that hides its overflow", () => {
    it.each(["{Enter}", "{Escape}", "blur"])(
      "should go back to where it was when %s ends an edit",
      async (end) => {
        const { getByText } = await renderThemed(
          <div style={{ width: "8rem", overflow: "hidden" }}>
            <Text.Editable
              id={ID}
              value={LONG_NAME}
              overflow="nowrap"
              onChange={() => {}}
            />
          </div>,
        );
        const el = getByText(LONG_NAME).element() as HTMLElement;
        const parent = el.parentElement as HTMLElement;
        parent.scrollLeft = 5;
        Text.edit(ID);
        await expect.poll(() => document.activeElement).toBe(el);
        await typeAndScroll(`${LONG_NAME}${LONG_NAME}`);
        expect(parent.scrollLeft).toBeGreaterThan(5);
        if (end === "blur") el.blur();
        else await userEvent.keyboard(end);
        await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
        expect(parent.scrollLeft).toBe(5);
      },
    );

    it("should go back to where it was after an edit of vertical text", async () => {
      const { getByText } = await renderThemed(
        <div style={{ height: "8rem", overflow: "hidden" }}>
          <Text.Editable
            value={LONG_NAME}
            overflow="nowrap"
            style={{ writingMode: "vertical-rl" }}
            onChange={() => {}}
          />
        </div>,
      );
      const el = getByText(LONG_NAME).element() as HTMLElement;
      const parent = el.parentElement as HTMLElement;
      parent.scrollTop = 5;
      fireEvent.doubleClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await typeAndScroll(`${LONG_NAME}${LONG_NAME}`);
      expect(parent.scrollTop).toBeGreaterThan(5);
      el.blur();
      await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
      expect(parent.scrollTop).toBe(5);
    });

    it("should keep its place when a double click selects a word", async () => {
      const { getByText } = await renderThemed(
        <div style={{ width: "8rem", overflow: "hidden" }}>
          <Text.Editable value={LONG_NAME} overflow="nowrap" onChange={() => {}} />
        </div>,
      );
      const el = getByText(LONG_NAME).element() as HTMLElement;
      const parent = el.parentElement as HTMLElement;
      fireEvent.doubleClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await typeAndScroll(`${LONG_NAME}${LONG_NAME}`);
      const place = parent.scrollLeft;
      expect(place).toBeGreaterThan(0);
      fireEvent.doubleClick(el);
      expect(parent.scrollLeft).toBe(place);
    });

    it("should stay where the user scrolled it on the side that scrolls", async () => {
      const { getByText } = await renderThemed(
        <div style={{ height: "4rem", overflowX: "hidden", overflowY: "auto" }}>
          <Text.Editable value="Name" onChange={() => {}} />
          <div style={{ height: "40rem" }} />
        </div>,
      );
      const el = getByText("Name").element() as HTMLElement;
      const parent = el.parentElement as HTMLElement;
      await userEvent.dblClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      parent.scrollTop = 30;
      el.blur();
      await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
      expect(parent.scrollTop).toBe(30);
    });
  });

  describe("an unchanged name", () => {
    it.each(["Name ", " Name", "Two  spaces"])(
      "should not commit %j when Enter ends the edit",
      async (name) => {
        const onChange = vi.fn();
        const { container } = await renderThemed(
          <Text.Editable id={ID} value={name} onChange={onChange} />,
        );
        const el = container.querySelector(`#${ID}`) as HTMLElement;
        await userEvent.dblClick(el);
        await expect.poll(() => document.activeElement).toBe(el);
        await userEvent.keyboard("{Enter}");
        await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
        expect(onChange).not.toHaveBeenCalled();
      },
    );

    it("should not commit when a blur ends the edit", async () => {
      const onChange = vi.fn();
      const { container, getByRole } = await renderThemed(
        <div>
          <Text.Editable id={ID} value="Name " onChange={onChange} />
          <button>Elsewhere</button>
        </div>,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      await userEvent.dblClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.click(getByRole("button", { name: "Elsewhere" }));
      await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
      expect(onChange).not.toHaveBeenCalled();
    });

    it.each(["Enter", "Escape"])(
      "should leave no text selected after %s",
      async (key) => {
        const { getByText } = await renderThemed(<Field />);
        const el = getByText("Name").element();
        await userEvent.dblClick(el);
        await expect.poll(() => window.getSelection()?.toString()).toBe("Name");
        await userEvent.keyboard(`{${key}}`);
        await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
        expect(window.getSelection()?.toString()).toBe("");
      },
    );

    it("should resolve asyncEdit as not renamed", async () => {
      const onChange = vi.fn();
      const { container } = await renderThemed(
        <Text.Editable id={ID} value="Two  spaces" onChange={onChange} />,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      const result = Text.asyncEdit(ID);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("{Enter}");
      const [, renamed] = await result;
      expect(renamed).toBe(false);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should commit a retyped name without the extra spaces", async () => {
      const onChange = vi.fn();
      const { container } = await renderThemed(
        <Text.Editable id={ID} value="Name " onChange={onChange} />,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      await userEvent.dblClick(el);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("Name{Enter}");
      await expect.poll(() => onChange.mock.calls).toEqual([["Name"]]);
    });
  });

  describe("a commit that its handler decides later", () => {
    it("should show the new name while the handler decides", async () => {
      const el = await renderDeciding(createDecision());
      await userEvent.keyboard("Renamed{Enter}");
      await expect.poll(() => el.getAttribute("contenteditable")).toBe("false");
      expect(el.textContent).toBe("Renamed");
    });

    it("should show the old name when the handler resolves false", async () => {
      const decision = createDecision();
      const el = await renderDeciding(decision);
      await userEvent.keyboard("Renamed{Enter}");
      await expect.poll(() => el.textContent).toBe("Renamed");
      decision.resolve(false);
      await expect.poll(() => el.textContent).toBe("Name");
    });

    it("should keep the new name when the handler resolves true", async () => {
      const decision = createDecision();
      const el = await renderDeciding(decision);
      await userEvent.keyboard("Renamed{Enter}");
      decision.resolve(true);
      await decision.promise;
      await expect.poll(() => el.textContent).toBe("Renamed");
    });

    it("should show the old name and log the error when the handler fails", async () => {
      const logged = vi.spyOn(console, "error").mockImplementation(() => {});
      const decision = createDecision();
      const el = await renderDeciding(decision);
      await userEvent.keyboard("Renamed{Enter}");
      const err = new Error("plan failed");
      decision.reject(err);
      await expect.poll(() => el.textContent).toBe("Name");
      expect(logged).toHaveBeenCalledWith(err);
      logged.mockRestore();
    });
  });

  describe("revert", () => {
    it("should show the old name again after an asyncEdit commit", async () => {
      const onChange = vi.fn();
      const { container } = await renderThemed(
        <Text.Editable id={ID} value="Name" onChange={onChange} />,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      const result = Text.asyncEdit(ID);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("Renamed{Enter}");
      expect(await result).toEqual(["Renamed", true]);
      expect(el.textContent).toBe("Renamed");
      Text.revert(ID, "Renamed");
      await expect.poll(() => el.textContent).toBe("Name");
    });

    it("should keep a commit of other text", async () => {
      const { container } = await renderThemed(
        <Text.Editable id={ID} value="Name" onChange={() => {}} />,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      const result = Text.asyncEdit(ID);
      await expect.poll(() => document.activeElement).toBe(el);
      await userEvent.keyboard("Renamed{Enter}");
      await result;
      Text.revert(ID, "Other");
      await expect.poll(() => el.textContent).toBe("Renamed");
    });

    it("should leave a field with no pending commit alone", async () => {
      const { container } = await renderThemed(
        <Text.Editable id={ID} value="Name" onChange={() => {}} />,
      );
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      Text.revert(ID, "Name");
      await expect.poll(() => el.textContent).toBe("Name");
    });
  });

  describe("reflows", () => {
    afterEach(() => vi.restoreAllMocks());

    interface ModeFieldProps extends Partial<Text.EditableProps> {
      mode: "horizontal-tb" | "vertical-rl";
    }

    // The writing mode comes from the parent, as on the label of a plot axis.
    const ModeField = ({ mode, ...rest }: ModeFieldProps): ReactElement => (
      <div style={{ writingMode: mode }}>
        <Text.Editable id={ID} value="Name" onChange={() => {}} {...rest} />
      </div>
    );

    // A reflow reads offsetHeight twice.
    const spyOnReflows = () => vi.spyOn(HTMLElement.prototype, "offsetHeight", "get");

    it.each([
      ["not reflow horizontal text", "horizontal-tb", 0],
      ["reflow vertical text", "vertical-rl", 2],
    ] as const)(
      "should %s when its value or its wrap width changes",
      async (_, mode, count) => {
        const { rerender } = await renderThemed(<ModeField mode={mode} />);
        const reflows = spyOnReflows();
        await rerender(<ModeField mode={mode} value="Other" />);
        expect(reflows).toHaveBeenCalledTimes(count);
        const style = { maxInlineSize: 100 };
        await rerender(<ModeField mode={mode} value="Other" style={style} />);
        expect(reflows).toHaveBeenCalledTimes(count * 2);
      },
    );

    it.each([
      ["not reflow horizontal text", "horizontal-tb", 0],
      ["reflow vertical text", "vertical-rl", 6],
    ] as const)("should %s on each key", async (_, mode, count) => {
      const { container } = await renderThemed(<ModeField mode={mode} />);
      const el = container.querySelector(`#${ID}`) as HTMLElement;
      Text.edit(ID);
      await expect.poll(() => document.activeElement).toBe(el);
      const reflows = spyOnReflows();
      await userEvent.keyboard("abc");
      expect(el.textContent).toBe("abc");
      expect(reflows).toHaveBeenCalledTimes(count);
    });
  });
});

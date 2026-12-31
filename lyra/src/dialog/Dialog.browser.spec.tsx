// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
// The pure entry leaves the act environment of the browser specs alone.
import { act, cleanup, fireEvent, render } from "@testing-library/react/pure";
import {
  type CSSProperties,
  type ReactElement,
  type ReactNode,
  Suspense,
  use,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import {
  afterEach,
  assert,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";

import { Button } from "@/button";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Flex } from "@/flex";
import { Input } from "@/input";
import { List } from "@/list";
import { renderKeyItem } from "@/list/testutil";
import { Menu } from "@/menu";
import { Portal } from "@/portal";
import { Shortcut } from "@/shortcut";
import { computed, placed, renderThemed, resolve, withMotion } from "@/styletest";
import { createRect } from "@/testutil";

const TALL = <div style={{ height: 2000, flexShrink: 0 }}>Tall</div>;
const WIDE = <p>{"wide ".repeat(200)}</p>;

const openDialog = async (
  variant: Dialog.FrameProps["variant"],
  content: ReactNode = <p>Content</p>,
  dialogProps: Dialog.DialogProps = {},
): Promise<{ trigger: Element; dialog: Element; unmount: () => unknown }> => {
  const { getByText, unmount } = await renderThemed(
    <Shortcut.Provider>
      <Dialog.Frame variant={variant}>
        <Dialog.Trigger>Toggle</Dialog.Trigger>
        <Dialog.Dialog {...dialogProps}>{content}</Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  const trigger = getByText("Toggle").element();
  await userEvent.click(trigger);
  await expect.element(page.getByRole("dialog")).toBeVisible();
  const dialog = page.getByRole("dialog").element();
  // toBeVisible accepts zero opacity, and the frame shows a floating dialog only once
  // it has placed it.
  await placed(dialog);
  return { trigger, dialog, unmount };
};

/** @returns the height of a floating dialog of the size, holding tall content. */
const capOf = async (size?: Dialog.DialogProps["size"]): Promise<number> => {
  const { dialog, unmount } = await openDialog("floating", TALL, { size });
  const { height } = dialog.getBoundingClientRect();
  await unmount();
  return height;
};

/** @returns the width of a floating dialog holding a long line of text. */
const widthOf = async (maxWidth?: string): Promise<number> => {
  const style: CSS.VarProperties =
    maxWidth == null ? {} : { "--pluto-dialog-max-width": maxWidth };
  const { dialog, unmount } = await openDialog("floating", WIDE, { style });
  const { width } = dialog.getBoundingClientRect();
  await unmount();
  return width;
};

/** @returns true when the element is the topmost one at its own center. */
const onTop = (el: Element): boolean => {
  const rect = el.getBoundingClientRect();
  const hit = document.elementFromPoint(
    rect.left + rect.width / 2,
    rect.top + rect.height / 2,
  );
  return hit != null && el.contains(hit);
};

/** @returns the element the locator finds, which must be an HTML element. */
const html = (locator: Locator): HTMLElement => {
  const el = locator.element();
  assert(el instanceof HTMLElement);
  return el;
};

/** @returns the surface of the modal in the native dialog. */
const surfaceOf = (dialog: Element): HTMLElement => {
  const surface = dialog.querySelector(`.${CSS.BE("dialog", "dialog")}`);
  assert(surface instanceof HTMLElement);
  return surface;
};

const button = (name: string): HTMLElement => html(page.getByRole("button", { name }));

const field = (name: string): HTMLElement => html(page.getByLabelText(name));

/** Opens a modal from the keyboard, so the trigger holds the focus in every engine. */
const openModal = async (
  content: ReactNode,
  behind?: ReactNode,
  props?: Dialog.DialogProps,
): Promise<{ trigger: HTMLElement; dialog: Element; unmount: () => unknown }> => {
  const { unmount } = await renderThemed(
    <Shortcut.Provider>
      {behind}
      <Dialog.Frame variant="modal">
        <Dialog.Trigger>Open</Dialog.Trigger>
        <Dialog.Dialog {...props}>{content}</Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>,
  );
  const trigger = button("Open");
  trigger.focus();
  await userEvent.keyboard("{Enter}");
  await expect.element(page.getByRole("dialog")).toBeVisible();
  return { trigger, dialog: page.getByRole("dialog").element(), unmount };
};

/** Opens a dropdown from the keyboard, between a field before it and one after it. */
const openDropdown = async (content: ReactNode): Promise<HTMLElement> => {
  await renderThemed(
    <Shortcut.Provider>
      <input aria-label="Before" />
      <Dialog.Frame>
        <Dialog.Trigger>Menu</Dialog.Trigger>
        <Dialog.Dialog>{content}</Dialog.Dialog>
      </Dialog.Frame>
      <input aria-label="After" />
    </Shortcut.Provider>,
  );
  const trigger = button("Menu");
  trigger.focus();
  await userEvent.keyboard("{Enter}");
  await expect.element(page.getByLabelText("Search")).toHaveFocus();
  return trigger;
};

/** A dropdown whose trigger grows to the left on a click in the dropdown. */
const Growing = (): ReactElement => {
  const [name, setName] = useState("Menu");
  return (
    <div style={{ display: "flex", justifyContent: "flex-end", width: "300px" }}>
      <Dialog.Frame>
        <Dialog.Trigger>{name}</Dialog.Trigger>
        <Dialog.Dialog>
          <button onClick={() => setName("A much longer menu")}>Grow</button>
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

/** A dropdown whose trigger a button outside it can widen while it is closed. */
const Widening = (): ReactElement => {
  const [name, setName] = useState("Menu");
  return (
    <div style={{ display: "flex", justifyContent: "flex-end", width: "300px" }}>
      <button onClick={() => setName("A much longer menu")}>Grow</button>
      <Dialog.Frame>
        <Dialog.Trigger>{name}</Dialog.Trigger>
        <Dialog.Dialog>
          <p>Content</p>
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

const SHORT_TEXT = "Short";
const LONG_TEXT = "A sentence that is much wider than the short one";

/**
 * A dropdown at the right edge whose text a button in it lengthens. It adds the line
 * count of the long text to the list as the change commits, before the frame can move
 * the dialog.
 */
const Lengthening = ({ lines }: { lines: number[] }): ReactElement => {
  const [text, setText] = useState(SHORT_TEXT);
  const ref = useRef<HTMLParagraphElement>(null);
  useLayoutEffect(() => {
    if (ref.current == null || text !== LONG_TEXT) return;
    const range = document.createRange();
    range.selectNodeContents(ref.current);
    lines.push(range.getClientRects().length);
  }, [text, lines]);
  return (
    <div style={{ display: "flex", justifyContent: "flex-end" }}>
      <Dialog.Frame>
        <Dialog.Trigger>Menu</Dialog.Trigger>
        <Dialog.Dialog>
          <p ref={ref}>{text}</p>
          <button onClick={() => setText(LONG_TEXT)}>Lengthen</button>
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

/** A dropdown whose content a button in it widens and narrows again. */
const Stretching = (): ReactElement => {
  const [width, setWidth] = useState(100);
  return (
    <div style={{ display: "flex", justifyContent: "flex-end", width: "724px" }}>
      <Dialog.Frame>
        <Dialog.Trigger>Menu</Dialog.Trigger>
        <Dialog.Dialog>
          <button style={{ width }} onClick={() => setWidth(width === 100 ? 500 : 100)}>
            Resize
          </button>
        </Dialog.Dialog>
      </Dialog.Frame>
    </div>
  );
};

/** A part of a trigger that opens the dialog against itself, as a tag does. */
const Part = ({
  name,
  style,
}: {
  name: string;
  style: CSSProperties;
}): ReactElement => {
  const { toggleAt } = Dialog.useContext();
  return (
    <button style={style} onClick={(e) => toggleAt(e.currentTarget)}>
      {name}
    </button>
  );
};

/** A trigger with one part at the middle of the window and one at its right edge. */
const Parts = (): ReactElement => (
  <Dialog.Frame>
    <div style={{ display: "flex", width: "1000px" }}>
      <Part name="Middle" style={{ marginLeft: 500 }} />
      <Part name="Edge" style={{ marginLeft: "auto" }} />
    </div>
    <Dialog.Dialog>
      <div style={{ width: 300, height: 50 }} />
    </Dialog.Dialog>
  </Dialog.Frame>
);

const ITEMS = Array.from({ length: 200 }, (_, i) => `item-${i}`);

const VirtualList = (): ReactElement => (
  <Shortcut.Provider>
    <Dialog.Frame>
      <Dialog.Trigger>Toggle</Dialog.Trigger>
      <Dialog.Dialog>
        <List.Frame data={ITEMS} virtual itemHeight={27}>
          <List.Scroll>
            <List.Items>{renderKeyItem}</List.Items>
          </List.Scroll>
        </List.Frame>
      </Dialog.Dialog>
    </Dialog.Frame>
  </Shortcut.Provider>
);

/** @returns a snapshot of each dialog added to the page, taken before it is painted. */
const watchDialogMounts = <T,>(snapshot: (dialog: Element) => T): T[] => {
  const snapshots: T[] = [];
  const observer = new MutationObserver((records) => {
    for (const { addedNodes } of records)
      for (const node of addedNodes) {
        if (!(node instanceof Element)) continue;
        const dialog =
          node.closest('[role="dialog"]') ?? node.querySelector('[role="dialog"]');
        if (dialog != null) snapshots.push(snapshot(dialog));
      }
  });
  observer.observe(document.body, { childList: true, subtree: true });
  onTestFinished(() => observer.disconnect());
  return snapshots;
};

/** An item that closes its dropdown when clicked, and cannot take the focus. */
const Pick = (): ReactElement => {
  const { close } = Dialog.useContext();
  return <div onClick={close}>Pick</div>;
};

const SEARCH = <input aria-label="Search" autoFocus />;

/** A dropdown that opens on a button it does not wrap. */
const Anchored = (): ReactElement => {
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  return (
    <Shortcut.Provider>
      <button ref={setAnchor}>Anchor</button>
      <Dialog.Frame id="anchored" anchor={anchor}>
        <Dialog.Dialog>{SEARCH}</Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>
  );
};

/** A field that opens a context menu, which takes the focus. */
const MenuTarget = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu menu={() => <Menu.Item itemKey="copy">Copy</Menu.Item>} {...ctx}>
      <input aria-label="Search" autoFocus onContextMenu={ctx.open} />
    </Menu.ContextMenu>
  );
};

const PAGE_KEYS = { page: ["R"] };

/** Runs on "R", as a command of the view behind a dialog does. */
const PageCommand = ({ onRun }: { onRun: () => void }): null => {
  Shortcut.useCommand("page", onRun);
  return null;
};

/**
 * A dropdown one area deeper than the context menu around it. A right click in the
 * dropdown opens the outer menu over it.
 */
const UnderMenu = (): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Shortcut.Provider>
      <Menu.ContextMenu
        menu={() => <Menu.Item itemKey="copy">Copy</Menu.Item>}
        {...ctx}
      >
        <div onContextMenu={ctx.open}>
          <Shortcut.Area active>
            <Dialog.Frame>
              <Dialog.Trigger>Menu</Dialog.Trigger>
              <Dialog.Dialog>{SEARCH}</Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Area>
        </div>
      </Menu.ContextMenu>
    </Shortcut.Provider>
  );
};

/** A dropdown holding another, whose button closes both in one render. */
const Nested = (): ReactElement => {
  const [visible, setVisible] = useState(false);
  return (
    <Shortcut.Provider>
      <Dialog.Frame visible={visible} onVisibleChange={setVisible}>
        <Dialog.Trigger>Menu</Dialog.Trigger>
        <Dialog.Dialog>
          <Dialog.Frame>
            <Dialog.Trigger>Inner</Dialog.Trigger>
            <Dialog.Dialog>
              <button onClick={() => setVisible(false)}>Done</button>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>
  );
};

/** A modal body that grows past the window when its button is clicked. */
const GrowingBody = (): ReactElement => {
  const [grown, setGrown] = useState(false);
  const style: CSSProperties = { height: grown ? window.innerHeight * 1.5 : 20 };
  return (
    <>
      <button onClick={() => setGrown(true)}>Grow</button>
      <div style={style} />
    </>
  );
};

/** A modal that renders again as it grows, since its owner holds what grows it. */
const GrowingModal = (): ReactElement => {
  const [grown, setGrown] = useState(false);
  const style: CSSProperties = { height: grown ? window.innerHeight * 0.7 : 20 };
  return (
    <Dialog.Frame variant="modal" initialVisible>
      <Dialog.Dialog>
        <button onClick={() => setGrown(true)}>Grow</button>
        <div style={style} />
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

/** A button that removes itself, so the focus falls out of the modal. */
const Vanishing = (): ReactElement => {
  const [shown, setShown] = useState(true);
  if (!shown) return <p>Gone</p>;
  return <button onClick={() => setShown(false)}>Vanish</button>;
};

/** A modal holding a dropdown between two fields. */
const DROPDOWN_FIELDS = (
  <>
    <input aria-label="First" />
    <Dialog.Frame>
      <Dialog.Trigger>Menu</Dialog.Trigger>
      <Dialog.Dialog>{SEARCH}</Dialog.Dialog>
    </Dialog.Frame>
    <input aria-label="Last" />
  </>
);

const FIELDS = (
  <>
    <input aria-label="First" />
    <input aria-label="Last" />
  </>
);

/** Opens one modal from another, as a palette command opens a modal. */
const Chain = (): ReactElement => {
  const [step, setStep] = useState<"first" | "second" | null>(null);
  const close = () => setStep(null);
  return (
    <Shortcut.Provider>
      <button onClick={() => setStep("first")}>Start</button>
      <Dialog.Frame variant="modal" visible={step === "first"} onVisibleChange={close}>
        <Dialog.Dialog>
          <button onClick={() => setStep("second")}>Next</button>
        </Dialog.Dialog>
      </Dialog.Frame>
      <Dialog.Frame variant="modal" visible={step === "second"} onVisibleChange={close}>
        <Dialog.Dialog>
          <input aria-label="Name" autoFocus />
        </Dialog.Dialog>
      </Dialog.Frame>
    </Shortcut.Provider>
  );
};

/** One frame that swaps its modal, or drops it and stays open. */
const Swap = (): ReactElement => {
  const [step, setStep] = useState<"first" | "second" | "page" | null>("first");
  return (
    <Shortcut.Provider>
      {step === "page" && <input aria-label="Page field" autoFocus />}
      <Dialog.Frame id="swap" variant="modal">
        <Dialog.Trigger>Start</Dialog.Trigger>
        {step === "first" && (
          <Dialog.Dialog>
            <button onClick={() => setStep("second")}>Next</button>
            <button onClick={() => setStep(null)}>Drop</button>
            <button onClick={() => setStep("page")}>Edit in page</button>
          </Dialog.Dialog>
        )}
        {step === "second" && (
          <Dialog.Dialog key="second">
            <input aria-label="Name" autoFocus />
          </Dialog.Dialog>
        )}
      </Dialog.Frame>
    </Shortcut.Provider>
  );
};

interface AnswerProps {
  answer: Promise<string>;
}

const Answer = ({ answer }: AnswerProps): ReactElement => <p>{use(answer)}</p>;

/** Two steps in one frame that suspend after they show, as a wait for data does. */
const Suspending = ({ answer }: AnswerProps): ReactElement => {
  const [step, setStep] = useState("first");
  const [asked, setAsked] = useState(false);
  return (
    <Shortcut.Provider>
      <Dialog.Frame variant="modal">
        <Dialog.Trigger>Start</Dialog.Trigger>
        <Suspense>
          <Dialog.Dialog key={step}>
            <button onClick={() => setStep("second")}>Next</button>
            <button onClick={() => setAsked(true)}>Ask</button>
            {asked && <Answer answer={answer} />}
          </Dialog.Dialog>
        </Suspense>
      </Dialog.Frame>
    </Shortcut.Provider>
  );
};

describe("Dialog", () => {
  describe.each(["connected", "floating", "modal"] as const)(
    "plain keys over a %s dialog",
    (variant) => {
      it("should not reach the page until the dialog closes", async () => {
        const onRun = vi.fn();
        const { getByText } = await renderThemed(
          <Shortcut.Provider bindings={PAGE_KEYS}>
            <PageCommand onRun={onRun} />
            <Dialog.Frame variant={variant}>
              <Dialog.Trigger>Toggle</Dialog.Trigger>
              <Dialog.Dialog>
                <p>Content</p>
              </Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        await userEvent.click(getByText("Toggle").element());
        await expect.element(page.getByRole("dialog")).toBeVisible();
        // A click on empty space of the dialog leaves the focus on the page.
        await userEvent.click(getByText("Content").element());
        await userEvent.keyboard("r");
        expect(onRun).not.toHaveBeenCalled();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        await userEvent.keyboard("r");
        expect(onRun).toHaveBeenCalledOnce();
      });
    },
  );

  describe("a trigger in a pack", () => {
    const CORNERS = ["top-left", "bottom-left", "top-right", "bottom-right"] as const;

    const cornersOf = async (children: ReactNode): Promise<string[]> => {
      const { getByRole } = await renderThemed(
        <Shortcut.Provider>
          <Flex.Box x pack>
            {children}
          </Flex.Box>
        </Shortcut.Provider>,
      );
      const trigger = getByRole("button", { name: "Pick" }).element();
      return CORNERS.map((corner) => computed(trigger, `border-${corner}-radius`));
    };

    const round = () => resolve("var(--pluto-border-radius)", "border-top-left-radius");

    const picker = (
      <Dialog.Frame>
        <Dialog.Trigger>Pick</Dialog.Trigger>
      </Dialog.Frame>
    );

    it("should square the corners that meet the next control", async () => {
      const corners = await cornersOf(
        <>
          {picker}
          <Button.Button>Set</Button.Button>
        </>,
      );
      expect(corners).toEqual([round(), round(), "0px", "0px"]);
    });

    it("should square the corners that meet the control before it", async () => {
      const corners = await cornersOf(
        <>
          <Button.Button>Set</Button.Button>
          {picker}
        </>,
      );
      expect(corners).toEqual(["0px", "0px", round(), round()]);
    });

    it("should keep every corner round when it is alone", async () => {
      expect(await cornersOf(picker)).toEqual([round(), round(), round(), round()]);
    });
  });

  describe("shadow trigger", () => {
    const renderShadow = async (disabled = false): Promise<Element> => {
      const { getByText } = await renderThemed(
        <Dialog.Frame>
          <Dialog.Trigger variant="shadow" disabled={disabled}>
            Value
          </Dialog.Trigger>
          <Dialog.Dialog>Content</Dialog.Dialog>
        </Dialog.Frame>,
      );
      return getByText("Value").element();
    };

    it("should draw no box at rest", async () => {
      const trigger = await renderShadow();
      expect(computed(trigger, "background-color")).toBe(resolve("transparent"));
      expect(computed(trigger, "border-top-color")).toBe(resolve("transparent"));
    });

    const caretOf = (trigger: Element): Element => {
      const caret = trigger.querySelector(`.${CSS.B("caret-animated")}`);
      assert(caret != null);
      return caret;
    };

    it("should hide its caret at rest", async () => {
      const trigger = await renderShadow();
      expect(computed(caretOf(trigger), "opacity")).toBe("0");
    });

    it("should show its caret on hover, in the color of every caret", async () => {
      const trigger = await renderShadow();
      await userEvent.hover(trigger);
      await expect.poll(() => computed(caretOf(trigger), "opacity")).toBe("1");
      expect(computed(caretOf(trigger), "color")).toBe(resolve("var(--pluto-gray-l9)"));
    });

    it("should show its caret on keyboard focus", async () => {
      const trigger = await renderShadow();
      assert(trigger instanceof HTMLElement);
      // Safari's Tab skips buttons, so a key press marks the focus as keyboard focus.
      await userEvent.keyboard("{Shift}");
      trigger.focus();
      expect(document.activeElement).toBe(trigger);
      await expect.poll(() => computed(caretOf(trigger), "opacity")).toBe("1");
    });

    it("should show its caret while open", async () => {
      const trigger = await renderShadow();
      await userEvent.click(trigger);
      await userEvent.unhover(trigger);
      await expect.poll(() => computed(caretOf(trigger), "opacity")).toBe("1");
    });

    it("should keep its caret hidden on hover while disabled", async () => {
      const trigger = await renderShadow(true);
      await userEvent.hover(trigger);
      expect(computed(caretOf(trigger), "opacity")).toBe("0");
    });
  });

  describe("dropdown", () => {
    it("should float on the overlay shadow, over the page", async () => {
      const { dialog } = await openDialog("floating");
      expect(computed(dialog, "position")).toBe("fixed");
      expect(computed(dialog, "box-shadow")).toBe(
        resolve("var(--pluto-shadow-overlay)", "box-shadow"),
      );
      expect(onTop(dialog)).toBe(true);
    });

    it("should focus an autoFocus field as it mounts, before the popover shows", async () => {
      // A closed popover gets display: none from the browser, which the surface's own
      // display overrides. Without it, React's autoFocus would focus nothing.
      const mounted: { display: string; focused: boolean; open: boolean }[] = [];
      const Field = (): ReactElement => {
        const ref = useRef<HTMLInputElement>(null);
        useLayoutEffect(() => {
          const surface = ref.current?.closest("[popover]");
          assert(surface != null);
          mounted.push({
            display: getComputedStyle(surface).display,
            focused: document.activeElement === ref.current,
            open: surface.matches(":popover-open"),
          });
        }, []);
        return <input ref={ref} aria-label="Search" autoFocus />;
      };
      await renderThemed(
        <Shortcut.Provider>
          <Dialog.Frame>
            <Dialog.Trigger>Menu</Dialog.Trigger>
            <Dialog.Dialog>
              <Field />
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      await userEvent.click(button("Menu"));
      await expect.element(page.getByLabelText("Search")).toHaveFocus();
      expect(mounted).toEqual([{ display: "flex", focused: true, open: false }]);
    });

    it("should show in the top layer", async () => {
      const { dialog } = await openDialog("floating");
      expect(dialog.matches(":popover-open")).toBe(true);
    });

    it("should start its entrance animation only once it is placed", async () => {
      const animations = watchDialogMounts((d) =>
        withMotion(() => computed(d, "animation-name")),
      );
      await openDialog("floating");
      expect(animations).toEqual(["none"]);
    });

    it("should open beside its trigger without covering it", async () => {
      const { trigger, dialog } = await openDialog("floating");
      const t = trigger.getBoundingClientRect();
      const d = dialog.getBoundingClientRect();
      expect(d.top >= t.bottom || d.bottom <= t.top).toBe(true);
    });

    it("should follow its trigger as the trigger moves", async () => {
      await renderThemed(<Growing />);
      await userEvent.click(button("Menu"));
      const dialog = page.getByRole("dialog").element();
      await placed(dialog);
      const before = dialog.getBoundingClientRect().left;
      await userEvent.click(button("Grow"));
      const trigger = button("A much longer menu");
      await expect
        .poll(() => dialog.getBoundingClientRect().left)
        .toBeCloseTo(trigger.getBoundingClientRect().left, 0);
      expect(dialog.getBoundingClientRect().left).toBeLessThan(before);
    });

    it("should open again hidden until it is placed at its trigger's new place", async () => {
      await renderThemed(<Widening />);
      await userEvent.click(button("Menu"));
      await placed(page.getByRole("dialog").element());
      await userEvent.click(button("Menu"));
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      await userEvent.click(button("Grow"));
      const shown = watchDialogMounts((d) => d.classList.contains(CSS.visible(true)));
      await userEvent.click(button("A much longer menu"));
      const dialog = page.getByRole("dialog").element();
      await placed(dialog);
      expect(shown).toEqual([false]);
      const { left } = button("A much longer menu").getBoundingClientRect();
      expect(dialog.getBoundingClientRect().left).toBeCloseTo(left, 0);
    });

    it("should window a virtual list each time it opens", async () => {
      await renderThemed(<VirtualList />);
      for (let open = 0; open < 2; open++) {
        await userEvent.click(button("Toggle"));
        const dialog = page.getByRole("dialog").element();
        await placed(dialog);
        await expect.element(page.getByText("item-0")).toBeVisible();
        await expect
          .poll(() => dialog.querySelectorAll(".lyra-list__item").length)
          .toBeLessThan(ITEMS.length);
        await userEvent.click(button("Toggle"));
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      }
    });

    it("should cap the height of tall content", async () => {
      expect(await capOf()).toBeLessThan(2000);
    });

    it("should cap a small dialog lower and a large one higher", async () => {
      const medium = await capOf();
      expect(await capOf("small")).toBeLessThan(medium);
      expect(await capOf("large")).toBeGreaterThan(medium);
    });

    it("should wrap its content at the maximum width its caller sets", async () => {
      expect(await widthOf()).toBeGreaterThan(300);
      expect(await widthOf("200px")).toBeCloseTo(200, 0);
    });

    describe("focus", () => {
      it("should move Tab through its own fields", async () => {
        await openDropdown(
          <>
            {SEARCH}
            <button>Add</button>
          </>,
        );
        await userEvent.tab();
        expect(document.activeElement).toBe(button("Add"));
      });

      it("should skip a control that visibility hides", async () => {
        await openDropdown(
          <>
            {SEARCH}
            <button style={{ visibility: "hidden" }}>Hidden</button>
            <button>Add</button>
          </>,
        );
        await userEvent.tab();
        expect(document.activeElement).toBe(button("Add"));
      });

      it("should close and pass the trigger on Tab from its last field", async () => {
        await openDropdown(SEARCH);
        await userEvent.tab();
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(field("After"));
      });

      it("should focus the trigger on Shift+Tab from its first field", async () => {
        const trigger = await openDropdown(SEARCH);
        await userEvent.tab({ shift: true });
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should focus the trigger on Escape", async () => {
        const trigger = await openDropdown(SEARCH);
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should focus the trigger when a click inside closes it", async () => {
        const trigger = await openDropdown(
          <>
            {SEARCH}
            <Pick />
          </>,
        );
        await userEvent.click(page.getByText("Pick"));
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should go on in the outer dropdown when Tab leaves an inner one", async () => {
        await openDropdown(
          <>
            {SEARCH}
            <Dialog.Frame>
              <Dialog.Trigger>Inner</Dialog.Trigger>
              <Dialog.Dialog>
                <input aria-label="Inner search" autoFocus />
              </Dialog.Dialog>
            </Dialog.Frame>
            <button>Add</button>
          </>,
        );
        button("Inner").focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Inner search")).toHaveFocus();
        await userEvent.tab();
        await expect
          .element(page.getByLabelText("Inner search"))
          .not.toBeInTheDocument();
        expect(document.activeElement).toBe(button("Add"));
      });

      it("should focus the outer trigger when both dropdowns close at once", async () => {
        await renderThemed(<Nested />);
        const trigger = button("Menu");
        trigger.focus();
        await userEvent.keyboard("{Enter}");
        button("Inner").focus();
        await userEvent.keyboard("{Enter}");
        button("Done").focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should leave Tab in a modal opened from it to the modal", async () => {
        await openDropdown(
          <>
            {SEARCH}
            <Dialog.Frame variant="modal">
              <Dialog.Trigger>Details</Dialog.Trigger>
              <Dialog.Dialog>{FIELDS}</Dialog.Dialog>
            </Dialog.Frame>
          </>,
        );
        button("Details").focus();
        await userEvent.keyboard("{Enter}");
        field("Last").focus();
        await userEvent.tab();
        expect(document.activeElement).toBe(field("First"));
        expect(page.getByLabelText("Search").query()).not.toBeNull();
      });

      it("should close when Tab moves the focus on from its trigger", async () => {
        const trigger = await openDropdown(SEARCH);
        trigger.focus();
        await userEvent.tab();
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(field("After"));
      });

      it("should close when a click on its trigger toggles it", async () => {
        const trigger = await openDropdown(SEARCH);
        await userEvent.click(trigger);
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should stay open while its context menu holds the focus", async () => {
        await openDropdown(<MenuTarget />);
        await userEvent.click(page.getByLabelText("Search"), { button: "right" });
        await expect.element(page.getByRole("menu")).toHaveFocus();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        expect(page.getByRole("dialog").query()).not.toBeNull();
      });

      it("should close a context menu over it before itself on Escape", async () => {
        await renderThemed(<UnderMenu />);
        button("Menu").focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        await userEvent.click(page.getByLabelText("Search"), { button: "right" });
        await expect.element(page.getByRole("menu")).toBeInTheDocument();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("menu")).not.toBeInTheDocument();
        expect(page.getByRole("dialog").query()).not.toBeNull();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should stay open when the window gives the focus back", async () => {
        await renderThemed(
          <Shortcut.Provider>
            <input aria-label="Before" />
            <Dialog.Frame id="menu">
              <Dialog.Trigger>Menu</Dialog.Trigger>
              <Dialog.Dialog>Content</Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        const before = field("Before");
        before.focus();
        Dialog.open("menu");
        await expect.element(page.getByRole("dialog")).toBeVisible();
        const dialog = page.getByRole("dialog").element();
        await placed(dialog);
        before.dispatchEvent(new FocusEvent("focusin", { bubbles: true }));
        await userEvent.keyboard("{Shift}");
        expect(button("Menu").getAttribute("aria-expanded")).toBe("true");
      });

      it("should stay open while its anchor holds the focus", async () => {
        await renderThemed(<Anchored />);
        Dialog.open("anchored");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        const dialog = page.getByRole("dialog").element();
        await placed(dialog);
        button("Anchor").focus();
        await userEvent.keyboard("{Shift}");
        const frame = document.getElementById("anchored");
        expect(frame?.classList.contains(CSS.visible(true))).toBe(true);
      });

      it("should leave the focus where a click outside puts it", async () => {
        await openDropdown(SEARCH);
        await userEvent.click(page.getByLabelText("Before"));
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(field("Before"));
      });

      describe("openOnFocusOutside", () => {
        const dialog = page.getByRole("dialog");

        beforeEach(async () => {
          await renderThemed(
            <Shortcut.Provider>
              <input aria-label="Before" />
              <Dialog.Frame initialVisible openOnFocusOutside>
                <input aria-label="Count" />
                <Dialog.Dialog>Message</Dialog.Dialog>
              </Dialog.Frame>
            </Shortcut.Provider>,
          );
          await expect.element(dialog).toBeVisible();
          field("Count").focus();
        });

        it("should stay open on a focus outside until a click outside", async () => {
          field("Before").focus();
          await scheduler.nextFrame();
          await expect.element(dialog).toBeVisible();
          await userEvent.click(page.getByLabelText("Before"));
          await expect.element(dialog).not.toBeInTheDocument();
        });

        it("should close on a key press outside, which still types", async () => {
          await userEvent.keyboard("1");
          await expect.element(dialog).toBeVisible();
          field("Before").focus();
          await userEvent.keyboard("2");
          await expect.element(dialog).not.toBeInTheDocument();
          await expect.element(page.getByLabelText("Before")).toHaveValue("2");
        });

        it("should close on Escape inside", async () => {
          await userEvent.keyboard("{Escape}");
          await expect.element(dialog).not.toBeInTheDocument();
        });
      });
    });
  });

  describe("modal", () => {
    describe("focus", () => {
      it("should take the focus on open", async () => {
        const { dialog } = await openModal(FIELDS);
        expect(document.activeElement).toBe(dialog);
      });

      it("should leave the focus on a field that takes it on open", async () => {
        await openModal(<input aria-label="Name" autoFocus />);
        expect(document.activeElement).toBe(field("Name"));
      });

      it("should move Tab from the modal to its first field", async () => {
        await openModal(FIELDS);
        await userEvent.tab();
        expect(document.activeElement).toBe(field("First"));
      });

      it("should move Shift+Tab from the modal to its last field", async () => {
        await openModal(FIELDS);
        await userEvent.tab({ shift: true });
        expect(document.activeElement).toBe(field("Last"));
      });

      it("should wrap Tab from the last field to the first", async () => {
        await openModal(FIELDS, <button>Behind</button>);
        field("Last").focus();
        await userEvent.tab();
        expect(document.activeElement).toBe(field("First"));
      });

      it("should wrap Shift+Tab from the first field to the last", async () => {
        await openModal(FIELDS, <button>Behind</button>);
        field("First").focus();
        await userEvent.tab({ shift: true });
        expect(document.activeElement).toBe(field("Last"));
      });

      it("should stop on buttons and skip disabled and hidden controls", async () => {
        await openModal(
          <>
            <input aria-label="First" />
            <button disabled>Off</button>
            <input aria-label="Hidden" hidden />
            <button>Save</button>
          </>,
        );
        field("First").focus();
        await userEvent.tab();
        expect(document.activeElement).toBe(button("Save"));
      });

      it("should skip a control that visibility hides", async () => {
        await openModal(
          <>
            <input aria-label="First" />
            <div style={{ visibility: "hidden" }}>
              <button>Hidden</button>
            </div>
            <button>Save</button>
          </>,
        );
        field("First").focus();
        await userEvent.tab();
        expect(document.activeElement).toBe(button("Save"));
      });

      it("should leave a Tab that a field handles to that field", async () => {
        await openModal(
          <>
            <input
              aria-label="Code"
              onKeyDown={(e) => {
                if (e.key === "Tab") e.preventDefault();
              }}
            />
            <input aria-label="Other" />
          </>,
        );
        field("Code").focus();
        await userEvent.tab();
        expect(document.activeElement).toBe(field("Code"));
      });

      it("should bring back focus that the page behind takes", async () => {
        await openModal(FIELDS, <button>Behind</button>);
        field("Last").focus();
        button("Behind").focus();
        expect(document.activeElement).toBe(field("Last"));
      });

      it("should leave the focus in a dropdown opened over the modal", async () => {
        await openModal(
          <Dialog.Frame>
            <Dialog.Trigger>Menu</Dialog.Trigger>
            <Dialog.Dialog>
              <input aria-label="Search" />
            </Dialog.Dialog>
          </Dialog.Frame>,
        );
        await userEvent.click(page.getByRole("button", { name: "Menu" }));
        field("Search").focus();
        expect(document.activeElement).toBe(field("Search"));
      });

      it("should go on in the modal when Tab leaves a dropdown", async () => {
        await openModal(DROPDOWN_FIELDS);
        button("Menu").focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        await userEvent.tab();
        await expect.element(page.getByLabelText("Search")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(field("Last"));
      });

      it("should focus the trigger when Shift+Tab leaves a dropdown", async () => {
        await openModal(DROPDOWN_FIELDS);
        const trigger = button("Menu");
        trigger.focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        await userEvent.tab({ shift: true });
        await expect.element(page.getByLabelText("Search")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should give the focus back to the opener on close", async () => {
        const { trigger } = await openModal(FIELDS);
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should give the focus back to the opener after a field took it", async () => {
        const { trigger } = await openModal(<input aria-label="Name" autoFocus />);
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should hold the focus only in the top modal", async () => {
        await openModal(
          <Dialog.Frame variant="modal">
            <Dialog.Trigger>Inner</Dialog.Trigger>
            <Dialog.Dialog>
              <input aria-label="Inner field" />
            </Dialog.Dialog>
          </Dialog.Frame>,
        );
        const inner = button("Inner");
        inner.focus();
        await userEvent.keyboard("{Enter}");
        await userEvent.tab();
        expect(document.activeElement).toBe(field("Inner field"));
        await userEvent.tab();
        expect(document.activeElement).toBe(field("Inner field"));
        await userEvent.keyboard("{Escape}");
        await expect
          .element(page.getByLabelText("Inner field"))
          .not.toBeInTheDocument();
        expect(document.activeElement).toBe(inner);
      });

      it("should give the focus to the first opener when a modal opens the next", async () => {
        await renderThemed(<Chain />);
        const start = button("Start");
        start.focus();
        await userEvent.keyboard("{Enter}");
        await userEvent.tab();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Name")).toHaveFocus();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(start);
      });

      describe("in a frame that stays open", () => {
        const openSwap = async (): Promise<HTMLElement> => {
          await renderThemed(<Swap />);
          const start = button("Start");
          start.focus();
          await userEvent.keyboard("{Enter}");
          return start;
        };

        it("should give the focus to the opener only after the last modal", async () => {
          const start = await openSwap();
          const onFocus = vi.fn();
          start.addEventListener("focus", onFocus);
          await userEvent.click(button("Next"));
          await expect.element(page.getByLabelText("Name")).toHaveFocus();
          expect(onFocus).not.toHaveBeenCalled();
          await userEvent.keyboard("{Escape}");
          await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
          expect(document.activeElement).toBe(start);
        });

        it("should give the focus to the opener when no modal takes the place", async () => {
          const start = await openSwap();
          await userEvent.click(button("Drop"));
          await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
          expect(document.activeElement).toBe(start);
        });

        it("should leave the focus in a field that takes it as the modal goes", async () => {
          await openSwap();
          await userEvent.click(button("Edit in page"));
          await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
          expect(document.activeElement).toBe(field("Page field"));
        });

        it("should give the focus back to an SVG element after the last modal", async () => {
          await renderThemed(<Swap />);
          const pipe = document.createElementNS("http://www.w3.org/2000/svg", "svg");
          pipe.tabIndex = 0;
          document.body.append(pipe);
          onTestFinished(() => pipe.remove());
          pipe.focus();
          act(() => Dialog.open("swap"));
          await userEvent.click(button("Next"));
          await expect.element(page.getByLabelText("Name")).toHaveFocus();
          await userEvent.keyboard("{Escape}");
          await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
          expect(document.activeElement).toBe(pipe);
        });

        it("should free the page while the modal suspends, then show it again", async () => {
          const { promise, resolve } = Promise.withResolvers<string>();
          await renderThemed(<Suspending answer={promise} />);
          const start = button("Start");
          start.focus();
          await userEvent.keyboard("{Enter}");
          await userEvent.click(button("Next"));
          await userEvent.click(button("Ask"));
          await expect.poll(() => document.querySelector("dialog:modal")).toBeNull();
          expect(document.activeElement).toBe(start);
          resolve("Ready");
          await expect.element(page.getByText("Ready")).toBeVisible();
          expect(document.querySelector("dialog:modal")).not.toBeNull();
          await userEvent.keyboard("{Escape}");
          await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
          expect(document.activeElement).toBe(start);
        });
      });
    });

    describe("name", () => {
      it("should name the native dialog by the label and description of its surface", async () => {
        const { dialog } = await openModal(
          <>
            <h2 id="modal-title">Settings</h2>
            <p id="modal-description">Changes apply to every window.</p>
          </>,
          undefined,
          { "aria-labelledby": "modal-title", "aria-describedby": "modal-description" },
        );
        expect(dialog.tagName).toBe("DIALOG");
        await expect.element(page.getByRole("dialog")).toHaveAccessibleName("Settings");
        await expect
          .element(page.getByRole("dialog"))
          .toHaveAccessibleDescription("Changes apply to every window.");
      });
    });

    describe("placement", () => {
      interface Placement {
        /** From the padding of the backdrop to the surface. */
        above: number;
        below: number;
        height: number;
      }

      const measure = (surface: HTMLElement): Placement => {
        const { parentElement: backdrop, offsetTop, offsetHeight: height } = surface;
        assert(backdrop != null);
        const style = getComputedStyle(backdrop);
        const paddingTop = parseFloat(style.paddingTop);
        const paddingBottom = parseFloat(style.paddingBottom);
        const above = offsetTop - paddingTop;
        const room = backdrop.clientHeight - paddingTop - paddingBottom;
        return { above, below: room - above - height, height };
      };

      /** Measures a modal whose content is as tall as the share of the window. */
      const measureOpen = async (
        share: number,
        props?: Dialog.DialogProps,
      ): Promise<Placement> => {
        const style: CSSProperties = { height: window.innerHeight * share };
        const { dialog, unmount } = await openModal(
          <div style={style} />,
          undefined,
          props,
        );
        const placement = measure(surfaceOf(dialog));
        await unmount();
        return placement;
      };

      it("should open a tall modal higher than a short one", async () => {
        const short = await measureOpen(0.3);
        const tall = await measureOpen(0.65);
        expect(tall.above).toBeGreaterThan(0);
        expect(tall.above).toBeLessThan(short.above);
      });

      it("should open every modal of up to 60% of the window at one height", async () => {
        const { above } = await measureOpen(0.1);
        expect((await measureOpen(0.55)).above).toBeCloseTo(above, 0);
      });

      it("should never open a modal lower than the center", async () => {
        const { above, below } = await measureOpen(0.88);
        expect(above).toBeGreaterThan(0);
        expect(above).toBeCloseTo(below, 0);
      });

      it("should fill the window with a modal that is too tall for it", async () => {
        const { above, below } = await measureOpen(1.5);
        expect(above).toBe(0);
        expect(below).toBeCloseTo(0, 0);
      });

      it("should open a modal where it fits at its full height", async () => {
        const full = await measureOpen(0.7);
        const small = await measureOpen(0.1, { fullHeight: full.height });
        expect(small.height).toBeLessThan(full.height);
        expect(small.above).toBeCloseTo(full.above, 0);
      });

      it("should go by its own height when it opens taller than its full height", async () => {
        const { above } = await measureOpen(0.88);
        const fullHeight = window.innerHeight * 0.7;
        expect((await measureOpen(0.88, { fullHeight })).above).toBeCloseTo(above, 0);
      });

      it("should keep a modal in the window when its full height does not fit", async () => {
        const fullHeight = window.innerHeight * 2;
        expect((await measureOpen(0.1, { fullHeight })).above).toBe(0);
      });

      it("should open a short modal higher in a window of 800 px or less", async () => {
        const { innerWidth, innerHeight } = window;
        onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
        await page.viewport(innerWidth, 801);
        const { above } = await measureOpen(0.3);
        await page.viewport(innerWidth, 800);
        const { above: higher } = await measureOpen(0.3);
        expect(higher).toBeGreaterThan(0);
        // More than the pixel that the window lost.
        expect(higher).toBeLessThan(above - 1);
      });

      it("should keep a modal under the max height its caller sets", async () => {
        const style: CSSProperties & Record<string, string> = {
          [CSS.variable("dialog-max-height")]: "100px",
        };
        expect((await measureOpen(0.7, { style })).height).toBe(100);
      });

      it("should hold its top still as it grows", async () => {
        await renderThemed(
          <Shortcut.Provider>
            <GrowingModal />
          </Shortcut.Provider>,
        );
        await expect.element(page.getByRole("dialog")).toBeVisible();
        const surface = surfaceOf(page.getByRole("dialog").element());
        const { offsetTop, offsetHeight } = surface;
        await userEvent.click(button("Grow"));
        await expect.poll(() => surface.offsetHeight).toBeGreaterThan(offsetHeight);
        expect(surface.offsetTop).toBe(offsetTop);
      });

      it("should keep a modal that grows past the window inside it", async () => {
        const { dialog } = await openModal(<GrowingBody />);
        const surface = surfaceOf(dialog);
        const { offsetTop } = surface;
        await userEvent.click(button("Grow"));
        await expect.poll(() => measure(surface).below).toBeCloseTo(0, 0);
        expect(surface.offsetTop).toBe(offsetTop);
      });

      it("should place a modal again when the window changes size", async () => {
        const { innerWidth, innerHeight } = window;
        onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
        const { dialog } = await openModal(<div style={{ height: innerHeight / 2 }} />);
        const surface = surfaceOf(dialog);
        await page.viewport(innerWidth, Math.round(innerHeight * 0.55));
        await expect
          .poll(() => {
            const { above, below } = measure(surface);
            return Math.abs(above - below);
          })
          .toBeLessThanOrEqual(1);
      });
    });

    describe("pending", () => {
      /** Opens a pending modal, and returns a function that ends its pending state. */
      const openPending = async (
        onVisibleChange = vi.fn(),
        content: (pending: boolean) => ReactNode = () => <p>Content</p>,
      ) => {
        let settle = (): void => {};
        const Pending = (): ReactElement => {
          const [pending, setPending] = useState(true);
          settle = () => setPending(false);
          return (
            <Dialog.Frame
              variant="modal"
              visible
              pending={pending}
              onVisibleChange={onVisibleChange}
            >
              <Dialog.Dialog aria-label="Pending">{content(pending)}</Dialog.Dialog>
            </Dialog.Frame>
          );
        };
        await renderThemed(
          <Shortcut.Provider>
            <Pending />
          </Shortcut.Provider>,
        );
        const dialog = document.querySelector("dialog");
        assert(dialog instanceof HTMLDialogElement);
        return { dialog, settle: () => act(settle), onVisibleChange };
      };

      it("should hold the page but draw nothing that the eye or a screen reader finds", async () => {
        const { dialog } = await openPending();
        expect(dialog.matches(":modal")).toBe(true);
        expect(getComputedStyle(dialog).visibility).toBe("hidden");
        expect(page.getByRole("dialog").query()).toBeNull();
        expect(page.getByText("Content").query()).not.toBeNull();
      });

      it("should draw and take the focus once pending ends", async () => {
        const { dialog, settle } = await openPending();
        settle();
        await expect.element(page.getByRole("dialog")).toBeVisible();
        expect(document.activeElement).toBe(dialog);
      });

      it("should place itself by the content that shows once pending ends", async () => {
        const { dialog, settle } = await openPending(vi.fn(), (pending) => (
          <div style={{ height: pending ? 20 : window.innerHeight * 0.7 }} />
        ));
        const surface = surfaceOf(dialog);
        const { offsetTop } = surface;
        settle();
        expect(surface.offsetTop).toBeLessThan(offsetTop);
      });

      it("should close on Escape while pending", async () => {
        const { onVisibleChange } = await openPending();
        await userEvent.keyboard("{Escape}");
        expect(onVisibleChange).toHaveBeenCalledWith(false);
      });

      it("should stay open through a click on the page while pending", async () => {
        const { dialog, settle, onVisibleChange } = await openPending();
        await userEvent.click(document.body, { force: true });
        expect(onVisibleChange).not.toHaveBeenCalled();
        expect(dialog.matches(":modal")).toBe(true);
        settle();
        await expect.element(page.getByRole("dialog")).toBeVisible();
      });
    });

    describe("native dialog", () => {
      it("should open as a modal dialog in the top layer", async () => {
        const { dialog } = await openModal(FIELDS);
        expect(dialog.tagName).toBe("DIALOG");
        expect(dialog.matches(":modal")).toBe(true);
      });

      it("should close on a click on the backdrop", async () => {
        await openModal(FIELDS);
        await userEvent.click(page.getByRole("dialog"), { position: { x: 4, y: 4 } });
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should stay open on a click on its surface", async () => {
        await openModal(<p>Surface</p>);
        await userEvent.click(page.getByText("Surface"));
        expect(page.getByRole("dialog").query()).not.toBeNull();
      });

      it("should close when the browser closes the dialog", async () => {
        const { trigger, dialog } = await openModal(FIELDS);
        assert(dialog instanceof HTMLDialogElement);
        dialog.close();
        await expect.element(trigger).toHaveAttribute("aria-expanded", "false");
        expect(document.querySelector("dialog")).toBeNull();
      });

      it("should show the dialog again when its owner keeps it open", async () => {
        await renderThemed(
          <Shortcut.Provider>
            <Dialog.Frame variant="modal" visible onVisibleChange={() => {}}>
              <Dialog.Dialog>Busy</Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        const dialog = page.getByRole("dialog").element();
        assert(dialog instanceof HTMLDialogElement);
        dialog.close();
        await expect.poll(() => dialog.matches(":modal")).toBe(true);
      });

      it("should ignore a close event that comes once the dialog shows again", async () => {
        const { trigger, dialog } = await openModal(FIELDS);
        act(() => void dialog.dispatchEvent(new Event("close")));
        expect(trigger.getAttribute("aria-expanded")).toBe("true");
      });

      it("should close nested dropdowns one Escape at a time before the modal", async () => {
        await openModal(
          <Dialog.Frame>
            <Dialog.Trigger>Outer</Dialog.Trigger>
            <Dialog.Dialog>
              <Dialog.Frame>
                <Dialog.Trigger>Inner</Dialog.Trigger>
                <Dialog.Dialog>
                  <p>Inner content</p>
                </Dialog.Dialog>
              </Dialog.Frame>
            </Dialog.Dialog>
          </Dialog.Frame>,
        );
        await userEvent.click(page.getByRole("button", { name: "Outer" }));
        await userEvent.click(page.getByRole("button", { name: "Inner" }));
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByText("Inner content")).not.toBeInTheDocument();
        await userEvent.keyboard("{Escape}");
        await expect
          .element(page.getByRole("button", { name: "Inner" }))
          .not.toBeInTheDocument();
        expect(page.getByRole("button", { name: "Outer" }).query()).not.toBeNull();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should render a dropdown in the dialog, over the modal", async () => {
        const { dialog } = await openModal(DROPDOWN_FIELDS);
        await userEvent.click(page.getByRole("button", { name: "Menu" }));
        const search = field("Search");
        const dropdown = search.closest("[role=dialog]");
        assert(dropdown instanceof HTMLElement);
        expect(dialog.contains(dropdown)).toBe(true);
        await placed(dropdown);
        expect(onTop(dropdown)).toBe(true);
        await userEvent.fill(page.getByLabelText("Search"), "abc");
        await expect.element(page.getByLabelText("Search")).toHaveValue("abc");
      });

      it("should close only an open dropdown on Escape", async () => {
        await openModal(DROPDOWN_FIELDS);
        const trigger = button("Menu");
        trigger.focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByLabelText("Search")).toHaveFocus();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByLabelText("Search")).not.toBeInTheDocument();
        expect(page.getByRole("dialog").query()).not.toBeNull();
        expect(document.activeElement).toBe(trigger);
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should close on Escape after the focused element goes away", async () => {
        await openModal(<Vanishing />);
        await userEvent.click(page.getByRole("button", { name: "Vanish" }));
        await expect.element(page.getByText("Gone")).toBeVisible();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      });

      it("should close on Escape in one of its fields", async () => {
        const { trigger } = await openModal(
          <Input.Text value="" onChange={() => {}} />,
        );
        page.getByRole("textbox").element().focus();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
        expect(document.activeElement).toBe(trigger);
      });

      it("should leave the modal and its dropdown open on Escape in a dropdown field", async () => {
        await openModal(
          <Dialog.Frame>
            <Dialog.Trigger>Menu</Dialog.Trigger>
            <Dialog.Dialog>
              <Input.Text value="" onChange={() => {}} autoFocus />
            </Dialog.Dialog>
          </Dialog.Frame>,
        );
        button("Menu").focus();
        await userEvent.keyboard("{Enter}");
        await expect.element(page.getByRole("textbox")).toHaveFocus();
        await userEvent.keyboard("{Escape}");
        await expect.element(page.getByRole("textbox")).not.toHaveFocus();
        expect(page.getByRole("textbox").query()).not.toBeNull();
        expect(page.getByRole("button", { name: "Menu" }).query()).not.toBeNull();
      });
    });

    it("should tint the whole window behind it", async () => {
      const { dialog } = await openDialog("modal");
      const bg = dialog.closest(`.${CSS.BE("dialog", "bg")}`)!;
      const rect = bg.getBoundingClientRect();
      expect(rect.width).toBe(window.innerWidth);
      expect(rect.height).toBe(window.innerHeight);
      expect(computed(bg, "background-color")).toBe(resolve("var(--pluto-gray-l8-40)"));
    });

    it("should sit on top of its background on the modal shadow", async () => {
      const { dialog } = await openDialog("modal");
      const surface = surfaceOf(dialog);
      expect(onTop(surface)).toBe(true);
      expect(computed(surface, "box-shadow")).toContain(
        resolve("var(--pluto-shadow-modal)", "box-shadow"),
      );
      expect(computed(surface, "border-top-left-radius")).toBe(
        resolve("var(--pluto-border-radius-large)", "border-top-left-radius"),
      );
    });
  });
});

describe("Dialog", () => {
  afterEach(cleanup);

  // These specs size their dialogs for a 1024 by 768 window.
  beforeEach(async () => {
    await page.viewport(1024, 768);
  });

  const renderToggle = () =>
    render(
      <Shortcut.Provider>
        <Dialog.Frame>
          <Dialog.Trigger>Toggle</Dialog.Trigger>
          <Dialog.Dialog>
            <p>Content</p>
          </Dialog.Dialog>
        </Dialog.Frame>
      </Shortcut.Provider>,
    );

  it("should not display the dialog content by default", () => {
    const c = renderToggle();
    expect(c.getByText("Toggle")).toBeTruthy();
    expect(c.queryByText("Content")).toBeNull();
  });

  it("should display the dialog content when the trigger is clicked", () => {
    const c = renderToggle();
    fireEvent.click(c.getByText("Toggle"));
    expect(c.getByText("Content")).toBeTruthy();
  });

  it("should toggle the dialog when the trigger is clicked again", () => {
    const c = renderToggle();
    fireEvent.click(c.getByText("Toggle"));
    fireEvent.click(c.getByText("Toggle"));
    expect(c.queryByText("Content")).toBeNull();
  });

  it("should hide the dialog when the escape key is pressed", () => {
    const c = renderToggle();
    fireEvent.click(c.getByText("Toggle"));
    fireEvent.keyDown(c.container, { key: "Escape", code: "Escape" });
    expect(c.queryByText("Content")).toBeNull();
  });

  describe("escape propagation", () => {
    const EscapeListener = ({ onEscape }: { onEscape: () => void }): null => {
      Shortcut.useCommand(Shortcut.CANCEL_COMMAND, onEscape);
      return null;
    };

    it("should stop propagation to lower-priority Escape subscribers when a non-modal dialog closes", () => {
      const onEscape = vi.fn();
      const c = render(
        <Shortcut.Provider>
          <EscapeListener onEscape={onEscape} />
          <Dialog.Frame variant="floating">
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      fireEvent.click(c.getByText("Toggle"));
      fireEvent.keyDown(c.container, { key: "Escape", code: "Escape" });
      expect(c.queryByText("Content")).toBeNull();
      expect(onEscape).not.toHaveBeenCalled();
    });

    it("should stop propagation to lower-priority Escape subscribers when a modal dialog closes", async () => {
      const onEscape = vi.fn();
      const c = render(
        <Shortcut.Provider>
          <EscapeListener onEscape={onEscape} />
          <Dialog.Frame variant="modal">
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      await userEvent.click(c.getByText("Toggle"));
      await userEvent.keyboard("{Escape}");
      expect(c.queryByText("Content")).toBeNull();
      expect(onEscape).not.toHaveBeenCalled();
    });

    it("should close nested floating dialogs one Escape at a time", () => {
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame variant="floating">
            <Dialog.Trigger>Outer</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Outer content</p>
              <Dialog.Frame variant="floating">
                <Dialog.Trigger>Inner</Dialog.Trigger>
                <Dialog.Dialog>
                  <p>Inner content</p>
                </Dialog.Dialog>
              </Dialog.Frame>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      fireEvent.click(c.getByText("Outer"));
      fireEvent.click(c.getByText("Inner"));
      fireEvent.keyDown(c.container, { key: "Escape", code: "Escape" });
      expect(c.queryByText("Inner content")).toBeNull();
      expect(c.queryByText("Outer content")).not.toBeNull();
      fireEvent.keyUp(c.container, { key: "Escape", code: "Escape" });
      fireEvent.keyDown(c.container, { key: "Escape", code: "Escape" });
      expect(c.queryByText("Outer content")).toBeNull();
    });

    it("should let Escape propagate to lower-priority subscribers when no dialog is open", () => {
      const onEscape = vi.fn();
      const c = render(
        <Shortcut.Provider>
          <EscapeListener onEscape={onEscape} />
          <Dialog.Frame variant="floating">
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      fireEvent.keyDown(c.container, { key: "Escape", code: "Escape" });
      expect(onEscape).toHaveBeenCalledOnce();
    });
  });

  describe("trigger accessibility", () => {
    it("should mark the trigger as the control of a collapsed dialog", () => {
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame>
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      const trigger = c.getByRole("button", { expanded: false });
      expect(trigger.getAttribute("aria-haspopup")).toEqual("dialog");
    });

    it("should expand the trigger while the dialog is visible", () => {
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame>
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      fireEvent.click(c.getByText("Toggle"));
      expect(c.getByRole("button", { expanded: true })).toBeTruthy();
    });

    it("should not announce a popup on a preview trigger", () => {
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame>
            <Dialog.Trigger preview>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      const trigger = c.getByText("Toggle");
      expect(trigger.getAttribute("aria-haspopup")).toBeNull();
      expect(trigger.getAttribute("aria-expanded")).toBeNull();
    });
  });

  describe("variants", () => {
    const VARIANTS: Dialog.Variant[] = ["connected", "floating", "modal"];
    VARIANTS.forEach((variant) => {
      it(`should display a ${variant} dialog`, () => {
        const c = render(
          <Shortcut.Provider>
            <Dialog.Frame variant={variant}>
              <Dialog.Trigger>Toggle</Dialog.Trigger>
              <Dialog.Dialog>
                <p>Content</p>
              </Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        fireEvent.click(c.getByText("Toggle"));
        expect(c.getByText("Content")).toBeTruthy();
        expect(c.getByRole("dialog")).toBeTruthy();
        const dialog = c.getByRole("dialog");
        const surface = variant === "modal" ? surfaceOf(dialog) : dialog;
        expect(surface.classList).toContain(`lyra--${variant}`);
      });
    });
  });
  describe("portal target", () => {
    const VARIANTS: Dialog.Variant[] = ["floating", "modal"];
    VARIANTS.forEach((variant) => {
      it(`should portal a ${variant} dialog into the root element by default`, () => {
        const root = document.createElement("div");
        root.id = "root";
        document.body.appendChild(root);
        const c = render(
          <Shortcut.Provider>
            <Dialog.Frame variant={variant} initialVisible>
              <Dialog.Dialog>Content</Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        expect(root.contains(c.getByRole("dialog"))).toBe(true);
        root.remove();
      });

      it(`should portal a ${variant} dialog into a Portal.Target`, () => {
        const target = document.createElement("div");
        document.body.appendChild(target);
        const c = render(
          <Shortcut.Provider>
            <Portal.Target element={target}>
              <Dialog.Frame variant={variant} initialVisible>
                <Dialog.Dialog>Content</Dialog.Dialog>
              </Dialog.Frame>
            </Portal.Target>
          </Shortcut.Provider>,
        );
        expect(target.contains(c.getByRole("dialog"))).toBe(true);
        target.remove();
      });
    });
  });
  describe("anchor", () => {
    afterEach(() => {
      vi.restoreAllMocks();
    });

    it("should place the dialog under the anchor instead of the frame", () => {
      const anchor = document.createElement("div");
      document.body.appendChild(anchor);
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
        this: Element,
      ) {
        return this === anchor ? createRect(400, 100, 100, 30) : createRect(0, 0, 0, 0);
      });
      vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(200);
      vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(100);
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame anchor={anchor} initialVisible>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      const el = c.getByRole("dialog");
      expect(el.style.left).toBe("400px");
      expect(parseFloat(el.style.top)).toBeGreaterThanOrEqual(130);
      anchor.remove();
    });
  });

  describe("open", () => {
    it("should open the frame with the given id", () => {
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame id="frame">
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      act(() => Dialog.open("frame"));
      expect(c.getByText("Content")).toBeTruthy();
    });

    it("should throw when the id names no frame", () => {
      render(<p id="paragraph">Text</p>);
      expect(() => Dialog.open("paragraph")).toThrow(
        "no dialog frame has the id paragraph",
      );
    });
  });

  describe("side", () => {
    it("should not wrap content that widens after it is placed", async () => {
      const lines: number[] = [];
      await renderThemed(<Lengthening lines={lines} />);
      await userEvent.click(button("Menu"));
      const dialog = page.getByRole("dialog").element();
      await placed(dialog);
      await userEvent.click(button("Lengthen"));
      expect(lines).toEqual([1]);
    });

    it("should keep a width that a component rule gives it", async () => {
      // One class in the layer of Lyra's components, the lowest place a caller's rule
      // can be.
      const sized = document.createElement("style");
      sized.textContent = "@layer lyra.components { .sized { width: 200px; } }";
      document.head.appendChild(sized);
      onTestFinished(() => sized.remove());
      await renderThemed(
        <Dialog.Frame>
          <Dialog.Trigger>Menu</Dialog.Trigger>
          <Dialog.Dialog className="sized">
            <p>{LONG_TEXT}</p>
          </Dialog.Dialog>
        </Dialog.Frame>,
      );
      await userEvent.click(button("Menu"));
      const dialog = page.getByRole("dialog").element();
      await placed(dialog);
      expect(dialog.getBoundingClientRect().width).toBe(200);
    });

    it("should open on its first side again after it closes", async () => {
      await renderThemed(<Stretching />);
      await userEvent.click(button("Menu"));
      const trigger = button("Menu").getBoundingClientRect();
      const dialog = (): DOMRect =>
        page.getByRole("dialog").element().getBoundingClientRect();
      const endsAtTrigger = (): boolean => Math.abs(dialog().right - trigger.right) < 1;
      await expect.poll(() => dialog().left).toBeCloseTo(trigger.left, 0);
      // Too wide to hang from the trigger's left, so it ends at the trigger's right.
      await userEvent.click(button("Resize"));
      await expect.poll(endsAtTrigger).toBe(true);
      // Narrow again, it keeps that side while it stays open.
      await userEvent.click(button("Resize"));
      await expect.poll(() => dialog().width < 200 && endsAtTrigger()).toBe(true);
      await userEvent.click(button("Menu"));
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      await userEvent.click(button("Menu"));
      await expect.element(page.getByRole("dialog")).toBeVisible();
      await expect.poll(() => dialog().left).toBeCloseTo(trigger.left, 0);
    });

    it("should pick its side again at another part of the trigger", async () => {
      await renderThemed(<Parts />);
      const dialog = (): DOMRect =>
        page.getByRole("dialog").element().getBoundingClientRect();
      await userEvent.click(button("Edge"));
      // Too wide to hang from the left of the edge part, so it ends at its right.
      const edge = button("Edge").getBoundingClientRect();
      await expect.poll(() => dialog().right).toBeCloseTo(edge.right, 0);
      await userEvent.click(button("Middle"));
      const middle = button("Middle").getBoundingClientRect();
      await expect.poll(() => dialog().left).toBeCloseTo(middle.left, 0);
    });
  });

  describe("window fit", () => {
    afterEach(() => {
      vi.restoreAllMocks();
    });

    const open = (
      target: DOMRect,
      dialog: DOMRect,
      variant?: Dialog.Variant,
      style?: CSSProperties,
    ): HTMLElement => {
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
        this: Element,
      ) {
        if (this.classList.contains("lyra-dialog__frame")) return target;
        return createRect(0, 0, 0, 0);
      });
      const isDialog = (el: HTMLElement): boolean =>
        el.classList.contains("lyra-dialog__dialog");
      vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
        function (this: HTMLElement) {
          return isDialog(this) ? dialog.width : 0;
        },
      );
      vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(
        function (this: HTMLElement) {
          return isDialog(this) ? dialog.height : 0;
        },
      );
      const c = render(
        <Shortcut.Provider>
          <Dialog.Frame variant={variant}>
            <Dialog.Trigger>Toggle</Dialog.Trigger>
            <Dialog.Dialog style={style}>
              <p>Content</p>
            </Dialog.Dialog>
          </Dialog.Frame>
        </Shortcut.Provider>,
      );
      fireEvent.click(c.getByText("Toggle"));
      // A window resize places the dialog before the resize observers fire.
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      return c.getByRole("dialog");
    };

    const variable = (el: HTMLElement, name: string): string =>
      el.style.getPropertyValue(`--pluto-dialog-${name}`);

    it("should keep a dialog wider than the window inside its edges", () => {
      const el = open(createRect(400, 100, 100, 30), createRect(0, 0, 1100, 100));
      expect(el.style.left).toBe("6px");
      expect(variable(el, "available-width")).toBe(`${window.innerWidth - 12}px`);
    });

    it("should limit a dialog below its trigger to the space under it", () => {
      const el = open(createRect(400, 100, 100, 30), createRect(0, 0, 200, 100));
      const top = parseFloat(el.style.top);
      expect(top).toBeGreaterThanOrEqual(130);
      expect(variable(el, "available-height")).toBe(
        `${window.innerHeight - top - 6}px`,
      );
    });

    it("should limit a dialog above its trigger to the space over it", () => {
      const bottomEdge = window.innerHeight - 40;
      const el = open(createRect(400, bottomEdge, 100, 30), createRect(0, 0, 200, 300));
      const bottom = parseFloat(el.style.bottom);
      expect(bottom).toBeGreaterThanOrEqual(window.innerHeight - bottomEdge);
      expect(variable(el, "available-height")).toBe(
        `${window.innerHeight - bottom - 6}px`,
      );
    });

    const resize = (): void => {
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
    };

    it("should clamp again when the dialog widens in place", () => {
      const el = open(createRect(400, 100, 100, 30), createRect(0, 0, 200, 100));
      expect(el.style.left).toBe("400px");
      vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
        function (this: HTMLElement) {
          return this.classList.contains("lyra-dialog__dialog") ? 620 : 0;
        },
      );
      resize();
      expect(el.style.left).toBe(`${window.innerWidth - 6 - 620}px`);
    });

    it("should shrink the available height when the window shrinks", () => {
      const el = open(createRect(400, 100, 100, 30), createRect(0, 0, 200, 100));
      const top = parseFloat(el.style.top);
      vi.spyOn(window, "innerHeight", "get").mockReturnValue(500);
      resize();
      expect(el.style.top).toBe(`${top}px`);
      expect(variable(el, "available-height")).toBe(`${500 - top - 6}px`);
    });

    it("should go back to its first side when the window widens again", () => {
      // Below and left-aligned fits the full window. At 650 pixels, only below and
      // right-aligned fits.
      const el = open(createRect(400, 100, 100, 30), createRect(0, 0, 300, 100));
      expect(el.style.left).toBe("400px");
      const width = vi.spyOn(window, "innerWidth", "get").mockReturnValue(650);
      resize();
      expect(el.style.left).toBe("200px");
      width.mockRestore();
      resize();
      expect(el.style.left).toBe("400px");
    });

    describe("a connected dialog with a min-width", () => {
      const MIN_WIDTH: CSSProperties = { minWidth: "300px" };

      it("should widen to its min-width past a narrower trigger", () => {
        const el = open(
          createRect(400, 100, 100, 30),
          createRect(0, 0, 100, 100),
          "connected",
          MIN_WIDTH,
        );
        expect(el.style.width).toBe("300px");
      });

      it("should match a trigger wider than its min-width", () => {
        const el = open(
          createRect(400, 100, 400, 30),
          createRect(0, 0, 400, 100),
          "connected",
          MIN_WIDTH,
        );
        expect(el.style.width).toBe("400px");
      });

      it("should keep a widened dialog inside the window edge", () => {
        const el = open(
          createRect(window.innerWidth - 120, 100, 100, 30),
          createRect(0, 0, 100, 100),
          "connected",
          MIN_WIDTH,
        );
        expect(el.style.width).toBe("300px");
        expect(parseFloat(el.style.left)).toBeLessThanOrEqual(
          window.innerWidth - 6 - 300,
        );
      });
    });

    describe("a dialog that outgrows its space", () => {
      // Stands in for the CSS limits: the dialog never grows past its own height
      // limit or the written space.
      const MAX_HEIGHT = 360;
      const grow = (natural: number): void => {
        vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(
          function (this: HTMLElement) {
            if (!this.classList.contains("lyra-dialog__dialog")) return 0;
            const available = parseFloat(variable(this, "available-height"));
            return Math.min(
              natural,
              MAX_HEIGHT,
              Number.isNaN(available) ? Infinity : available,
            );
          },
        );
        resize();
      };

      it("should move above the trigger when there is more room above", () => {
        const el = open(createRect(400, 500, 100, 30), createRect(0, 0, 200, 100));
        expect(el.style.top).not.toBe("");
        grow(300);
        expect(el.style.top).toBe("");
        expect(parseFloat(el.style.bottom)).toBeGreaterThanOrEqual(
          window.innerHeight - 500,
        );
      });

      it("should stay below the trigger when there is more room below", () => {
        // The dialog fits on both sides, so only the order of the sides decides.
        vi.spyOn(window, "innerHeight", "get").mockReturnValue(465);
        const el = open(createRect(400, 215, 100, 30), createRect(0, 0, 200, 100));
        grow(2000);
        expect(el.style.bottom).toBe("");
        expect(parseFloat(el.style.top)).toBeGreaterThanOrEqual(245);
      });

      it("should stay below the trigger when the dialog fits", () => {
        const el = open(createRect(400, 500, 100, 30), createRect(0, 0, 200, 100));
        grow(150);
        expect(el.style.bottom).toBe("");
        expect(parseFloat(el.style.top)).toBeGreaterThanOrEqual(530);
      });
    });
  });
});

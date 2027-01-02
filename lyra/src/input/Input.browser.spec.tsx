// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render } from "@testing-library/react";
import {
  cloneElement,
  Profiler,
  type ReactElement,
  useLayoutEffect,
  useRef,
} from "react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, server, userEvent } from "vitest/browser";

import { Button } from "@/button";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Icon } from "@/icon";
import { Input } from "@/input";
import { Shortcut } from "@/shortcut";
import {
  computed,
  height,
  renderThemed,
  resolve,
  withMotionAsync,
  withScrollbars,
} from "@/styletest";

const renderInput = async (
  props: Partial<Input.TextProps> = {},
): Promise<{ input: Element; box: Element }> => {
  const { getByRole } = await renderThemed(
    <Input.Text value="" onChange={() => {}} placeholder="Name" {...props} />,
  );
  const input = getByRole("textbox").element();
  return { input, box: input.closest(`.${CSS.B("input")}`)! };
};

const background = (el: Element): string => computed(el, "background-color");

// The left edge of the text, past the input's own padding.
const textStart = (input: Element): number =>
  input.getBoundingClientRect().left + parseFloat(computed(input, "padding-left"));

describe("Input", () => {
  describe("selectOnFocus", () => {
    const selected = (input: HTMLInputElement): string =>
      input.value.slice(input.selectionStart ?? 0, input.selectionEnd ?? 0);

    const setup = async () => {
      const { getByRole, getByText } = await renderThemed(
        <>
          <Input.Text value="80" onChange={() => {}} endContent="psi" selectOnFocus />
          <button>Elsewhere</button>
        </>,
      );
      return {
        input: getByRole("textbox").element() as HTMLInputElement,
        elsewhere: getByText("Elsewhere").element() as HTMLButtonElement,
      };
    };

    it("should select the whole value at each click that focuses the input", async () => {
      const { input, elsewhere } = await setup();
      for (let i = 0; i < 3; i++) {
        await userEvent.click(input);
        expect(selected(input)).toBe("80");
        await userEvent.click(elsewhere);
        act(() => input.blur());
      }
    });

    it("should select the whole value at each click on its units", async () => {
      const { input, elsewhere } = await setup();
      const units = page.getByText("psi");
      for (let i = 0; i < 3; i++) {
        await userEvent.click(units, { force: true });
        expect(document.activeElement).toBe(input);
        expect(selected(input)).toBe("80");
        await userEvent.click(elsewhere);
        act(() => input.blur());
      }
    });

    it("should keep the caret at a click on the units of the focused input", async () => {
      const { input } = await setup();
      await userEvent.click(input);
      await userEvent.click(input);
      await userEvent.click(page.getByText("psi"), { force: true });
      expect(document.activeElement).toBe(input);
      expect(selected(input)).toBe("");
    });

    it.each([
      ["the value", "80"],
      ["the units", "psi"],
    ])(
      "should place the caret at a click on %s of an input that a key focused",
      async (_, text) => {
        const { input, elsewhere } = await setup();
        act(() => elsewhere.focus());
        await userEvent.tab({ shift: true });
        expect(document.activeElement).toBe(input);
        act(() => input.setSelectionRange(2, 2));
        await userEvent.click(text === "80" ? input : page.getByText(text), {
          force: true,
        });
        expect(selected(input)).toBe("");
      },
    );

    it("should select the whole value at a click that brings the window back", async () => {
      const { input } = await setup();
      await userEvent.click(input);
      await userEvent.click(input);
      expect(selected(input)).toBe("");
      // A window that leaves keeps the input as its active element.
      fireEvent.blur(input);
      fireEvent.focus(input);
      await userEvent.click(input);
      expect(selected(input)).toBe("80");
      await userEvent.click(input);
      expect(selected(input)).toBe("");
    });

    it("should select the whole value at a click after an Esc", async () => {
      const { input } = await setup();
      await userEvent.click(input);
      await userEvent.keyboard("{Escape}");
      expect(document.activeElement).not.toBe(input);
      await userEvent.click(input);
      expect(selected(input)).toBe("80");
    });

    it("should place the caret at a second click in the focused input", async () => {
      const { input } = await setup();
      await userEvent.click(input);
      await userEvent.click(input);
      expect(document.activeElement).toBe(input);
      expect(selected(input)).toBe("");
    });
  });

  it.each([false, true])(
    "should keep the place of the text when a textarea starts to scroll, flush %s",
    async (flush) => {
      await withScrollbars(async () => {
        const area = (value: string) => (
          <Input.Text
            area
            flush={flush}
            value={value}
            onChange={() => {}}
            style={{ height: 60 }}
          />
        );
        const { getByRole, rerender } = await renderThemed(area("One line"));
        const el = getByRole("textbox").element() as HTMLTextAreaElement;
        // WebKit joins the lines of a textarea that does not wrap.
        el.style.whiteSpace = "pre-wrap";
        const measure = () => ({
          left: parseFloat(computed(el, "padding-left")),
          right:
            el.offsetWidth - el.clientWidth + parseFloat(computed(el, "padding-right")),
          scrolls: el.scrollHeight > el.clientHeight,
        });
        const short = measure();
        expect(short.scrolls).toBe(false);
        // Only WebKit shows a scroll bar here.
        if (server.browser === "webkit") expect(short.right).toBe(short.left);
        await rerender(area("Line\n".repeat(30)));
        expect(measure()).toEqual({ ...short, scrolls: true });
      });
    },
  );

  it("should start the placeholder of a textarea where its text starts", async () => {
    const { input } = await renderInput({ area: true });
    expect(getComputedStyle(input, "::placeholder").paddingLeft).toBe("0px");
  });

  it("should paint from the outlined rest tokens", async () => {
    const { box } = await renderInput();
    expect(background(box)).toBe(resolve("var(--pluto-fill-rest)"));
    expect(computed(box, "border-top-color")).toBe(resolve("var(--pluto-gray-l7)"));
  });

  it("should be as tall as the medium height token", async () => {
    const { box } = await renderInput();
    expect(height(box)).toBe(
      parseFloat(resolve("var(--pluto-height-medium)", "height")),
    );
  });

  it("should ring itself in the primary color while focused", async () => {
    const { input, box } = await renderInput();
    await userEvent.click(input);
    const primary = resolve("var(--pluto-primary-z)");
    expect(computed(box, "border-top-color")).toBe(primary);
    expect(computed(box, "box-shadow")).toContain(primary);
  });

  it("should keep its rest fill under the pointer while focused", async () => {
    const { input, box } = await renderInput();
    await userEvent.click(input);
    expect(background(box)).toBe(resolve("var(--pluto-fill-rest)"));
  });

  it("should take the hover fill when hovered without focus", async () => {
    const { box } = await renderInput();
    await userEvent.hover(box);
    expect(background(box)).toBe(resolve("var(--pluto-fill-hover)"));
  });

  it("should show the neighbors of a shadow input only on hover or focus", async () => {
    const { getByRole } = await renderThemed(
      <Input.Text value="" onChange={() => {}} variant="shadow">
        <Button.Button>Copy</Button.Button>
      </Input.Text>,
    );
    const copy = getByRole("button").element();
    const input = getByRole("textbox").element();
    const opacity = () => computed(copy, "opacity");
    await userEvent.unhover(input);
    await expect.poll(opacity).toBe("0");
    await userEvent.hover(input);
    await expect.poll(opacity).toBe("1");
    await userEvent.unhover(input);
    await expect.poll(opacity).toBe("0");
    act(() => (input as HTMLInputElement).focus());
    await expect.poll(opacity).toBe("1");
  });

  it("should color its placeholder with the placeholder token", async () => {
    const { input } = await renderInput();
    expect(getComputedStyle(input, "::placeholder").color).toBe(
      resolve("var(--pluto-text-placeholder)"),
    );
  });

  it("should dim its placeholder when disabled", async () => {
    const { input } = await renderInput({ disabled: true });
    expect(getComputedStyle(input, "::placeholder").color).toBe(
      resolve("var(--pluto-text-disabled)"),
    );
  });

  describe.each(["error", "warning"] as const)("%s status", (status) => {
    const VALUE = { value: "12", endContent: "Hz" };

    it.each([
      ["a text input", <Input.Text key="text" value="12" onChange={() => {}} />],
      ["a textarea", <Input.Text key="area" area value="12" onChange={() => {}} />],
      [
        "a numeric input",
        <Input.Numeric key="numeric" value={12} onChange={() => {}} />,
      ],
    ])("should show on the border of %s, not on its value", async (_, control) => {
      const { getByRole } = await renderThemed(
        <>
          {control}
          {cloneElement(control, { key: "marked", status })}
        </>,
      );
      const inputs = getByRole("textbox").elements();
      const plain = mustAt(inputs, 0);
      const marked = mustAt(inputs, 1);
      const border = (input: Element): string =>
        computed(input.closest(`.${CSS.B("input")}`)!, "border-top-color");
      expect(computed(marked, "color")).toBe(computed(plain, "color"));
      expect(border(marked)).toBe(resolve(`var(--pluto-${status}-z)`));
      expect(border(marked)).not.toBe(border(plain));
    });

    it("should show the focus of any input, and its status again after a blur", async () => {
      const { input, box } = await renderInput({ ...VALUE, status });
      const text = resolve("var(--pluto-text-color)");
      await userEvent.hover(box);
      expect(computed(input, "color")).toBe(text);
      expect(computed(box, "border-top-color")).toBe(
        resolve(`var(--pluto-${status}-p1)`),
      );
      await userEvent.click(input);
      expect(computed(input, "color")).toBe(text);
      expect(computed(box, "border-top-color")).toBe(resolve("var(--pluto-primary-z)"));
      await userEvent.unhover(box);
      act(() => (input as HTMLInputElement).blur());
      expect(computed(box, "border-top-color")).toBe(
        resolve(`var(--pluto-${status}-z)`),
      );
    });

    it("should keep the color of the unit", async () => {
      const { box } = await renderInput({ ...VALUE, status });
      const unit = box.querySelector(`.${CSS.BE("input", "end-content")}`)!;
      expect(computed(unit, "color")).toBe(resolve("var(--pluto-gray-l9)"));
    });

    it("should dim the value of a disabled input", async () => {
      const { input } = await renderInput({ ...VALUE, status, disabled: true });
      expect(computed(input, "color")).toBe(resolve("var(--pluto-text-disabled)"));
    });

    it.each(["shadow", "text"] as const)(
      "should color the value of a %s input, which has no border",
      async (variant) => {
        const { input } = await renderInput({ ...VALUE, status, variant });
        expect(computed(input, "color")).not.toBe(resolve("var(--pluto-text-color)"));
      },
    );
  });

  it("should clip a placeholder wider than the input and fade its end", async () => {
    const { container } = await renderThemed(
      <div style={{ width: "10rem" }}>
        <Input.Text
          value=""
          onChange={() => {}}
          placeholder={<>A placeholder far wider than its input</>}
        />
      </div>,
    );
    const placeholder = container.querySelector(`.${CSS.BE("input", "placeholder")}`)!;
    expect(placeholder.scrollWidth).toBeGreaterThan(placeholder.clientWidth);
    expect(computed(placeholder, "overflow-x")).toBe("hidden");
    await withMotionAsync(async () => {
      await expect
        .poll(() => computed(placeholder, "mask-image"))
        .toContain("gradient");
    });
  });

  describe("start icon", () => {
    const renderIconInputs = async () => {
      const { getByPlaceholder } = await renderThemed(
        <>
          <Input.Text value="" onChange={() => {}} placeholder="text" variant="text" />
          <Input.Text
            value=""
            onChange={() => {}}
            placeholder="text icon"
            variant="text"
            startContent={<Icon.Search />}
          />
          <Input.Text
            value=""
            onChange={() => {}}
            placeholder="outlined icon"
            startContent={<Icon.Search />}
          />
        </>,
      );
      const parts = (placeholder: string) => {
        const input = getByPlaceholder(placeholder, { exact: true }).element();
        const box = input.closest(`.${CSS.B("input")}`)!;
        const icon = box.querySelector("svg")?.getBoundingClientRect();
        return { input, left: box.getBoundingClientRect().left, icon };
      };
      return {
        text: parts("text"),
        textIcon: parts("text icon"),
        outlinedIcon: parts("outlined icon"),
      };
    };

    it("should sit in a text variant where its text sits without one", async () => {
      const { text, textIcon } = await renderIconInputs();
      expect(textIcon.icon!.left - textIcon.left).toBe(
        textStart(text.input) - text.left,
      );
    });

    it("should keep a text variant's text as clear as an outlined one", async () => {
      const { textIcon, outlinedIcon } = await renderIconInputs();
      expect(textStart(textIcon.input) - textIcon.icon!.right).toBe(
        textStart(outlinedIcon.input) - outlinedIcon.icon!.right,
      );
    });
  });

  describe("slot button", () => {
    const renderSlotButton = async (props: Partial<Input.TextProps> = {}) => {
      let pressed = 0;
      const { getByRole } = await renderThemed(
        <Input.Text
          value=""
          onChange={() => {}}
          placeholder="Name"
          {...props}
          startContent={
            <Button.Button aria-label="Pick color" onClick={() => pressed++}>
              <Icon.Add />
            </Button.Button>
          }
        />,
      );
      return {
        button: getByRole("button", { name: "Pick color" }),
        input: () => getByRole("textbox").element(),
        pressed: () => pressed,
      };
    };

    it("should take a click on a button in the start content", async () => {
      const { button, pressed } = await renderSlotButton();
      await userEvent.click(button);
      expect(pressed()).toBe(1);
    });

    it("should leave a slot button of a preview input inert", async () => {
      const { button, pressed } = await renderSlotButton({ preview: true });
      await userEvent.click(button, { force: true });
      expect(pressed()).toBe(0);
    });

    it("should leave a slot button of a disabled input inert", async () => {
      const { button, pressed } = await renderSlotButton({ disabled: true });
      await userEvent.click(button, { force: true });
      expect(pressed()).toBe(0);
    });

    it("should not focus the input on a press of a slot button", async () => {
      const { button, input } = await renderSlotButton();
      await userEvent.click(button);
      expect(document.activeElement).not.toBe(input());
    });

    it("should leave a press in a dialog that a slot button opens to the dialog", async () => {
      const { getByRole } = await renderThemed(
        <Shortcut.Provider>
          <Input.Text
            value=""
            onChange={() => {}}
            placeholder="Name"
            startContent={
              <Color.Swatch
                value="#ff0000"
                onChange={() => {}}
                aria-label="Pick color"
              />
            }
          />
        </Shortcut.Provider>,
      );
      await userEvent.click(getByRole("button", { name: "Pick color" }));
      const hex = page.getByRole("textbox", { name: "Hex" });
      await userEvent.click(hex);
      expect(document.activeElement).toBe(hex.element());
    });
  });

  // A render in the callback of an input's ResizeObserver flushes pending updates
  // inside the observer loop. One that resizes an observed ancestor fails the loop.
  it("should mark a value that a resize cuts without a render", async () => {
    const onRender = vi.fn();
    const { getByRole } = await renderThemed(
      <Profiler id="input" onRender={onRender}>
        <Input.Text value="A long value" onChange={() => {}} />
      </Profiler>,
    );
    const input = getByRole("textbox").element();
    assert(input instanceof HTMLElement);
    input.style.width = "40rem";
    await expect.poll(() => input.classList.contains(CSS.M("cut"))).toBe(false);
    onRender.mockClear();
    input.style.width = "4rem";
    await expect.poll(() => input.classList.contains(CSS.M("cut"))).toBe(true);
    expect(onRender).not.toHaveBeenCalled();
  });

  it("should not loop the observer when the mark of a cut value resizes an ancestor", async () => {
    const loops: string[] = [];
    const handleError = ({ message }: ErrorEvent): void => {
      if (message.startsWith("ResizeObserver loop")) loops.push(message);
    };
    window.addEventListener("error", handleError);
    onTestFinished(() => window.removeEventListener("error", handleError));
    // As WebKit does when a restyle lays out the scrollbars of a modal again.
    const grow = document.createElement("style");
    const cut = `.grows:has(.${CSS.M("cut")})::after`;
    grow.textContent = `${cut} { content: ""; display: block; height: 6px; }`;
    document.head.appendChild(grow);
    onTestFinished(() => grow.remove());
    const { getByRole } = await renderThemed(
      <div className="grows">
        <Input.Text value="A long value" onChange={() => {}} />
      </div>,
    );
    const input = getByRole("textbox").element();
    const ancestor = input.closest(".grows");
    assert(input instanceof HTMLElement && ancestor != null);
    const observer = new ResizeObserver(() => {});
    observer.observe(ancestor);
    onTestFinished(() => observer.disconnect());
    input.style.width = "40rem";
    await expect.poll(() => input.classList.contains(CSS.M("cut"))).toBe(false);
    input.style.width = "4rem";
    await expect.poll(() => input.classList.contains(CSS.M("cut"))).toBe(true);
    await scheduler.nextFrame();
    expect(loops).toEqual([]);
  });

  it("should mark a cut value before the first paint", async () => {
    let cut: boolean | undefined;
    const Reader = (): ReactElement => {
      const ref = useRef<HTMLInputElement>(null);
      // A layout effect of a parent runs after the input's, and before the paint.
      useLayoutEffect(() => {
        cut = ref.current?.classList.contains(CSS.M("cut"));
      }, []);
      return (
        <div style={{ width: "4rem" }}>
          <Input.Text ref={ref} full="x" value="A long value" onChange={() => {}} />
        </div>
      );
    };
    await renderThemed(<Reader />);
    expect(cut).toBe(true);
  });

  it("should cancel a pending mark when it unmounts", async () => {
    const { getByRole, unmount } = await renderThemed(
      <Input.Text value="A long value" onChange={() => {}} />,
    );
    const input = getByRole("textbox").element();
    assert(input instanceof HTMLElement);
    input.style.width = "4rem";
    await expect.poll(() => input.classList.contains(CSS.M("cut"))).toBe(true);
    await scheduler.nextFrame();
    let isResized = false;
    const unmounted = new Promise<void>((resolve) => {
      // This observer calls after the input's own, so the mark is pending.
      const observer = new ResizeObserver(() => {
        if (!isResized) return;
        observer.disconnect();
        void Promise.resolve(unmount()).then(resolve);
      });
      observer.observe(input);
    });
    await scheduler.nextFrame();
    await scheduler.nextFrame();
    isResized = true;
    input.style.width = "5rem";
    await unmounted;
    await scheduler.nextFrame();
    await scheduler.nextFrame();
    // An element off the page measures as not cut, so a late mark removes the class.
    expect(input.isConnected).toBe(false);
    expect(input.classList.contains(CSS.M("cut"))).toBe(true);
  });

  it("should keep the fade of a cut value through a render", async () => {
    const props = { value: "A long value", onChange: () => {} };
    const { getByRole, rerender } = await renderThemed(<Input.Text {...props} />);
    const input = getByRole("textbox").element();
    assert(input instanceof HTMLElement);
    input.style.width = "4rem";
    await expect.poll(() => computed(input, "mask-image")).toContain("gradient");
    await rerender(<Input.Text {...props} className="other" />);
    expect(computed(input, "mask-image")).toContain("gradient");
  });

  it("should stack above the packed button beside it", async () => {
    const { getByRole } = await renderThemed(
      <Input.Text value="" onChange={() => {}} placeholder="Name">
        <Button.Button>Go</Button.Button>
      </Input.Text>,
    );
    const box = getByRole("textbox")
      .element()
      .closest(`.${CSS.B("input")}`)!;
    const button = getByRole("button", { name: "Go" }).element();
    expect(Number(computed(box, "z-index"))).toBeGreaterThan(
      Number(computed(button, "z-index")),
    );
  });

  describe("joined buttons", () => {
    const renderJoined = async (props: Partial<Input.TextProps> = {}) => {
      const { getByRole } = await renderThemed(
        <Input.Text value="" onChange={() => {}} placeholder="Key" full="x" {...props}>
          <Button.Button variant="outlined" aria-label="Load">
            <Icon.Add />
          </Button.Button>
          <Button.Button variant="outlined" disabled>
            Activate
          </Button.Button>
        </Input.Text>,
      );
      const input = getByRole("textbox").element();
      return {
        box: input.closest(`.${CSS.B("input")}`)!,
        load: getByRole("button", { name: "Load" }).element(),
        activate: getByRole("button", { name: "Activate" }).element(),
      };
    };

    it("should draw one border at each join", async () => {
      const { box, load, activate } = await renderJoined();
      expect(computed(load, "border-left-width")).toBe("0px");
      expect(computed(activate, "border-left-width")).toBe("0px");
      expect(load.getBoundingClientRect().left).toBeCloseTo(
        box.getBoundingClientRect().right,
        1,
      );
    });

    it("should keep the field's border on a disabled button", async () => {
      const { box, activate } = await renderJoined();
      expect(computed(activate, "border-top-color")).toBe(
        computed(box, "border-top-color"),
      );
    });

    it("should match a disabled field's own border on its buttons", async () => {
      const { box, activate } = await renderJoined({ disabled: true });
      expect(computed(box, "border-top-color")).toBe(resolve("var(--pluto-gray-l4)"));
      expect(computed(activate, "border-top-color")).toBe(
        computed(box, "border-top-color"),
      );
    });

    it("should keep the left border of a button beside a shadow input", async () => {
      const { load } = await renderJoined({ variant: "shadow" });
      expect(computed(load, "border-left-width")).toBe("1px");
    });
  });

  describe("time editor", () => {
    it("should close on Enter and give the focus to the trigger", async () => {
      await renderThemed(
        <Shortcut.Provider>
          <Input.DateTime
            value={String(TimeStamp.now().valueOf())}
            onChange={() => {}}
            aria-label="Start"
          />
        </Shortcut.Provider>,
      );
      const trigger = page.getByRole("button", { name: "Start" }).element();
      assert(trigger instanceof HTMLElement);
      trigger.focus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("textbox")).toHaveFocus();
      await expect.element(page.getByRole("menuitem").first()).toBeVisible();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      expect(document.activeElement).toBe(trigger);
    });

    it("should stay closed after a click on a reading of an inline editor", async () => {
      await renderThemed(
        <Shortcut.Provider>
          <Input.TimeSpan
            inline
            value={TimeSpan.HOUR.nanoseconds}
            onChange={() => {}}
            aria-label="Period"
          />
        </Shortcut.Provider>,
      );
      await userEvent.click(page.getByRole("textbox", { name: "Period" }));
      const reading = page.getByRole("menuitem").first();
      await expect.element(reading).toBeVisible();
      await userEvent.click(reading);
      await expect.element(page.getByRole("dialog")).not.toBeInTheDocument();
      expect(page.getByRole("textbox", { name: "Period" }).element()).not.toBe(
        document.activeElement,
      );
    });

    it("should keep the edit when the field takes the focus back", async () => {
      await renderThemed(
        <Shortcut.Provider>
          <Input.TimeSpan
            inline
            value={TimeSpan.HOUR.nanoseconds}
            onChange={() => {}}
            aria-label="Period"
          />
        </Shortcut.Provider>,
      );
      const field = page.getByRole("textbox", { name: "Period" });
      await userEvent.click(field);
      await userEvent.fill(field, "90s");
      await userEvent.click(page.getByRole("dialog"), { position: { x: 1, y: 1 } });
      await userEvent.click(field);
      await expect.element(field).toHaveValue("90s");
    });
  });
});

describe("Input", () => {
  describe("Text", () => {
    describe("keyboard handlers", () => {
      it("should close a modal on one Escape from an input in it", () => {
        const c = render(
          <Shortcut.Provider>
            <Dialog.Frame variant="modal">
              <Dialog.Trigger>Open</Dialog.Trigger>
              <Dialog.Dialog>
                <Input.Text value="" onChange={vi.fn()} aria-label="Name" />
              </Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        fireEvent.click(c.getByText("Open"));
        const input = c.getByLabelText("Name");
        act(() => input.focus());
        fireEvent.keyDown(input, { key: "Escape", code: "Escape" });
        expect(c.queryByLabelText("Name")).toBeNull();
      });

      it("should close only a dropdown in a modal on Escape from its search", () => {
        const c = render(
          <Shortcut.Provider>
            <Dialog.Frame variant="modal">
              <Dialog.Trigger>Open</Dialog.Trigger>
              <Dialog.Dialog>
                <p>Modal content</p>
                <Dialog.Frame variant="connected">
                  <Dialog.Trigger>Pick</Dialog.Trigger>
                  <Dialog.Dialog>
                    <Input.Search value="" onChange={vi.fn()} aria-label="Search" />
                  </Dialog.Dialog>
                </Dialog.Frame>
              </Dialog.Dialog>
            </Dialog.Frame>
          </Shortcut.Provider>,
        );
        fireEvent.click(c.getByText("Open"));
        fireEvent.click(c.getByText("Pick"));
        const search = c.getByLabelText("Search");
        act(() => search.focus());
        fireEvent.keyDown(search, { key: "Escape", code: "Escape" });
        fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
        expect(c.queryByLabelText("Search")).toBeNull();
        const content = c.getByText("Modal content");
        fireEvent.keyDown(content, { key: "Escape", code: "Escape" });
        expect(c.queryByText("Modal content")).toBeNull();
      });
    });
  });
});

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

import { Color } from "@/color";
import { Input } from "@/input";
import { Select } from "@/select";
import type { Status } from "@/status";
import { computed, renderThemed, resolve } from "@/styletest";
import { Theming } from "@/theming";

const textbox = (name?: string): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name });

const frame = (el: HTMLElement = textbox()): HTMLElement => {
  const f = el.closest<HTMLElement>(".lyra-input, .lyra-input__switch");
  if (f == null) throw new Error("The control has no frame");
  return f;
};

/** @returns the tooltip text a hover on the anchor shows. */
const hoverTip = (anchor: HTMLElement = frame()): string | null => {
  vi.useFakeTimers();
  try {
    anchor.getBoundingClientRect = () => new DOMRect(0, 0, 100, 20);
    fireEvent.pointerOver(anchor, { pointerType: "mouse" });
    act(() => {
      vi.advanceTimersByTime(2000);
    });
    return screen.queryByRole("tooltip")?.textContent ?? null;
  } finally {
    vi.useRealTimers();
  }
};

const byClass = (className: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(`.${className}`);
  if (el == null) throw new Error(`Nothing has the class ${className}`);
  return el;
};

const PORTS = Array.from({ length: 12 }, (_, i) => `ai${i}`);

const ports = (): ReactElement => (
  <Select.Simple<string> value="ai1" onChange={vi.fn()} resourceName="port">
    {PORTS.map((port) => (
      <Select.Item key={port} itemKey={port}>
        {port}
      </Select.Item>
    ))}
  </Select.Simple>
);

const input = (props: Partial<Input.TextProps> = {}): ReactElement => (
  <Input.Text value="9" onChange={vi.fn()} {...props} />
);

interface ItemOptions {
  status?: Status.Variant;
  helpText?: string;
  showLabel?: boolean;
  showHelpText?: boolean;
  messageID?: string;
  control?: ReactElement;
}

const item = ({
  status,
  helpText,
  showLabel = false,
  showHelpText = false,
  messageID,
  control = input(),
}: ItemOptions = {}): ReactElement => (
  <Input.Item
    label="Line"
    showLabel={showLabel}
    showHelpText={showHelpText}
    messageID={messageID}
    status={status}
    helpText={helpText}
  >
    {control}
  </Input.Item>
);

/** Asserts that the focused textbox stays mounted as an error comes and goes. */
const expectFocusKept = (options: ItemOptions): void => {
  const { rerender } = render(item({ ...options, status: "success", helpText: "" }));
  const el = textbox();
  el.focus();
  rerender(item({ ...options, status: "error", helpText: "port1 has 8 lines" }));
  expect(textbox()).toBe(el);
  expect(document.activeElement).toBe(el);
  rerender(item({ ...options, status: "success", helpText: "" }));
  expect(textbox()).toBe(el);
  expect(document.activeElement).toBe(el);
};

// sideButtons is a button group with a button for each of two sides.
const sideButtons = (): ReactElement => (
  <Select.Buttons<string> value="top" onChange={vi.fn()}>
    <Select.Item itemKey="top">Top</Select.Item>
    <Select.Item itemKey="left">Left</Select.Item>
  </Select.Buttons>
);

describe("Input.Item", () => {
  describe("with no help text", () => {
    it("should mark its input with an error", () => {
      render(item({ status: "error", helpText: "port1 has 8 lines" }));
      expect(textbox().getAttribute("aria-invalid")).toBe("true");
      expect(frame().className).toContain("lyra--status-error");
    });

    it("should show the status message in the input's tooltip", () => {
      render(item({ status: "error", helpText: "port1 has 8 lines" }));
      expect(hoverTip()).toBe("port1 has 8 lines");
    });

    it("should tint its input with a warning without marking it invalid", () => {
      render(item({ status: "warning", helpText: "Slow" }));
      expect(frame().className).toContain("lyra--status-warning");
      expect(textbox().getAttribute("aria-invalid")).toBeNull();
    });

    it("should leave its input unmarked without a status", () => {
      render(item({ status: "success", helpText: "" }));
      expect(frame().className).not.toContain("lyra--status");
      expect(textbox().getAttribute("aria-invalid")).toBeNull();
      expect(hoverTip()).toBeNull();
    });

    it("should keep the focused input as an error shows and clears", () => {
      expectFocusKept({});
    });

    it("should show the input's own tooltip while it has no error", () => {
      const control = input({ tooltip: "Zero-based" });
      const { rerender } = render(item({ control }));
      expect(hoverTip()).toBe("Zero-based");
      rerender(item({ control, status: "error", helpText: "Out of range" }));
      expect(hoverTip()).toBe("Out of range");
    });

    it("should let the input's own status win", () => {
      render(
        item({
          status: "error",
          helpText: "Bad",
          control: input({ status: "warning" }),
        }),
      );
      expect(frame().className).toContain("lyra--status-warning");
      expect(frame().className).not.toContain("lyra--status-error");
    });

    it("should show the status on a labeled input", () => {
      render(item({ showLabel: true, status: "error", helpText: "Bad" }));
      expect(textbox("Line").getAttribute("aria-invalid")).toBe("true");
      expect(hoverTip()).toBe("Bad");
    });

    it("should mark a switch with an error", () => {
      render(
        item({
          status: "error",
          helpText: "Must be on",
          control: <Input.Switch value={false} onChange={vi.fn()} aria-label="On" />,
        }),
      );
      const el = screen.getByRole("checkbox", { name: "On" });
      expect(el.getAttribute("aria-invalid")).toBe("true");
      expect(hoverTip(frame(el))).toBe("Must be on");
    });

    it("should mark a select with an error", () => {
      render(
        item({
          status: "error",
          helpText: "Port in use",
          control: (
            <Select.Simple<string> value="1" onChange={vi.fn()} resourceName="port">
              <Select.Item itemKey="1">ai0</Select.Item>
            </Select.Simple>
          ),
        }),
      );
      const trigger = screen.getByRole("button", { name: /ai0/ });
      expect(trigger.getAttribute("aria-invalid")).toBe("true");
      expect(trigger.className).toContain("lyra--status-error");
      expect(hoverTip(trigger)).toBe("Port in use");
    });

    it("should mark a multi select with an error", () => {
      render(
        item({
          status: "error",
          helpText: "Pick a label",
          control: (
            <Select.Simple<string>
              multiple
              value={["1"]}
              onChange={vi.fn()}
              resourceName="label"
            >
              <Select.Item itemKey="1">Cold</Select.Item>
            </Select.Simple>
          ),
        }),
      );
      const trigger = byClass("lyra-dialog__trigger");
      expect(trigger.getAttribute("aria-invalid")).toBe("true");
      expect(trigger.className).toContain("lyra--status-error");
      expect(hoverTip(trigger)).toBe("Pick a label");
    });

    it("should mark each button of a button group with an error", () => {
      render(
        item({
          status: "error",
          helpText: "Pick a side",
          control: sideButtons(),
        }),
      );
      for (const name of ["Top", "Left"]) {
        const button = screen.getByRole("button", { name });
        expect(button.className).toContain("lyra--status-error");
        expect(button.getAttribute("aria-invalid")).toBe("true");
      }
      expect(hoverTip(byClass("lyra-select-btns"))).toBe("Pick a side");
    });

    it("should mark a color swatch with an error", () => {
      render(
        <Theming.Provider>
          {item({
            status: "error",
            helpText: "Too dark",
            control: <Color.Swatch value="#000000" onChange={vi.fn()} />,
          })}
        </Theming.Provider>,
      );
      const swatch = byClass("lyra-color-swatch");
      expect(swatch.getAttribute("aria-invalid")).toBe("true");
      expect(swatch.className).toContain("lyra--status-error");
      expect(hoverTip(swatch)).toBe("Too dark");
    });

    it("should mark a time input with an error", () => {
      render(
        item({
          status: "error",
          helpText: "Too long",
          control: <Input.TimeSpan value={1000} onChange={vi.fn()} />,
        }),
      );
      const trigger = byClass("lyra-time-editor__trigger");
      expect(trigger.getAttribute("aria-invalid")).toBe("true");
      expect(trigger.className).toContain("lyra--status-error");
      expect(hoverTip(trigger)).toBe("Too long");
    });

    it("should leave a control inside its input unmarked", () => {
      render(
        item({
          status: "error",
          helpText: "Bad",
          control: input({
            "aria-label": "Outer",
            children: input({ "aria-label": "Inner" }),
          }),
        }),
      );
      expect(textbox("Outer").getAttribute("aria-invalid")).toBe("true");
      expect(textbox("Inner").getAttribute("aria-invalid")).toBeNull();
    });

    it("should leave an input in a labeled item inside it unmarked", () => {
      render(
        item({
          status: "error",
          helpText: "Bad",
          control: <Input.Item label="Inner">{input()}</Input.Item>,
        }),
      );
      expect(textbox().getAttribute("aria-invalid")).toBeNull();
    });
  });

  describe("with its message in a text outside it", () => {
    const failed = { status: "error", helpText: "Bad", messageID: "line" } as const;

    it("should mark the input and describe it by the text, with no tooltip", () => {
      render(item(failed));
      expect(frame().className).toContain("lyra--status-error");
      expect(textbox().getAttribute("aria-invalid")).toBe("true");
      expect(textbox().getAttribute("aria-describedby")).toBe("line");
      expect(hoverTip()).toBeNull();
    });

    it("should keep focus as an error comes and goes", () => {
      expectFocusKept({ messageID: "line" });
    });
  });

  describe("with help text", () => {
    it("should show the message as help text, not in a tooltip", () => {
      render(
        item({ showLabel: true, showHelpText: true, status: "error", helpText: "Bad" }),
      );
      expect(screen.getByText("Bad")).toBeTruthy();
      expect(hoverTip()).toBeNull();
    });

    describe.each(["error", "warning"] as const)("%s border", (status) => {
      const marked = (control: ReactElement): ReactElement =>
        item({ showLabel: true, showHelpText: true, status, helpText: "Bad", control });
      const show = async (control: ReactElement): Promise<void> => {
        await renderThemed(marked(control));
      };
      const border = (el: Element): string => computed(el, "border-top-color");
      const statusColor = (): string => resolve(`var(--pluto-${status}-z)`);
      const colors = (root: Element): string[] =>
        [...root.querySelectorAll("*")].map((e) => computed(e, "color"));

      const CONTROLS: [string, ReactElement, string][] = [
        ["a text input", input(), "lyra-input"],
        ["a textarea", input({ area: true }), "lyra-input"],
        [
          "a numeric input",
          <Input.Numeric key="numeric" value={1} onChange={vi.fn()} />,
          "lyra-input",
        ],
        [
          "a time input",
          <Input.TimeSpan key="time" value={1000} onChange={vi.fn()} />,
          "lyra-time-editor__trigger",
        ],
        [
          "a typed time input",
          <Input.TimeSpan key="typed" inline value={1000} onChange={vi.fn()} />,
          "lyra-input",
        ],
        [
          "a date input",
          <Input.DateTime key="date" value="2026-01-01T00:00:00Z" onChange={vi.fn()} />,
          "lyra-time-editor__trigger",
        ],
        ["a select", ports(), "lyra-dialog__trigger"],
        [
          "a multi select",
          <Select.Simple<string>
            key="multiple"
            multiple
            value={["1"]}
            onChange={vi.fn()}
            resourceName="label"
          >
            <Select.Item itemKey="1">Cold</Select.Item>
          </Select.Simple>,
          "lyra-dialog__trigger",
        ],
        [
          "a color swatch",
          <Color.Swatch key="swatch" value="#000000" onChange={vi.fn()} />,
          "lyra-color-swatch",
        ],
      ];

      it.each(CONTROLS)(
        "should show on %s, not on its value",
        async (_, control, className) => {
          const { container } = await renderThemed(
            <>
              {control}
              {marked(control)}
            </>,
          );
          const [plain, el] = container.querySelectorAll(`.${className}`);
          expect(border(el)).toBe(statusColor());
          expect(colors(el)).toEqual(colors(plain));
        },
      );

      it.each(CONTROLS)(
        "should give way to the focus of %s and come back after it",
        async (_, control, className) => {
          const { container } = await renderThemed(
            <>
              {control}
              {marked(control)}
            </>,
          );
          const [plain, el] = container.querySelectorAll<HTMLElement>(`.${className}`);
          const look = (root: Element): string[] => [
            computed(root, "border-top-color"),
            computed(root, "box-shadow"),
            computed(root, "outline-style"),
            ...colors(root),
          ];
          const target = (root: HTMLElement): HTMLElement =>
            root.querySelector<HTMLElement>("input, textarea") ?? root;
          act(() => target(plain).focus());
          const focused = look(plain);
          act(() => target(el).focus());
          expect(look(el)).toEqual(focused);
          act(() => target(el).blur());
          expect(border(el)).toBe(statusColor());
        },
      );

      it("should turn blue on a focused input", async () => {
        await show(input());
        act(() => textbox().focus());
        expect(border(frame())).toBe(resolve("var(--pluto-primary-z)"));
        expect(computed(frame(), "outline-style")).toBe("none");
        expect(textbox().getAttribute("aria-describedby")).not.toBeNull();
      });

      it("should leave a select while its list is open", async () => {
        await show(ports());
        const trigger = byClass("lyra-dialog__trigger");
        fireEvent.click(trigger);
        expect(trigger.getAttribute("aria-expanded")).toBe("true");
        await expect.poll(() => border(trigger)).toBe(resolve("var(--pluto-gray-l7)"));
      });

      it.each(["text", "shadow"] as const)(
        "should not color a %s input, which has no border",
        async (variant) => {
          await show(input({ variant }));
          expect(frame().className).not.toContain("lyra--status");
          expect(computed(textbox(), "color")).toBe(resolve("var(--pluto-text-color)"));
        },
      );

      it("should not color a preview", async () => {
        await show(input({ preview: true, value: "On" }));
        expect(byClass("lyra-input").className).not.toContain("lyra--status");
      });

      it("should keep the border of a disabled input", async () => {
        await show(input({ disabled: true }));
        expect(border(frame())).toBe(resolve("var(--pluto-gray-l4)"));
      });

      it("should not color a text button group", async () => {
        await show(sideButtons());
        const button = screen.getByRole("button", { name: "Top" });
        expect(button.className).not.toContain("lyra--status");
      });
    });

    it("should mark an input with an error and describe it by its help text", () => {
      render(
        item({ showLabel: true, showHelpText: true, status: "error", helpText: "Bad" }),
      );
      const el = textbox("Line");
      expect(el.getAttribute("aria-invalid")).toBe("true");
      const id = el.getAttribute("aria-describedby");
      expect(id).not.toBeNull();
      expect(document.getElementById(id ?? "")?.textContent).toBe("Bad");
    });

    it("should describe each button of a button group by its help text", () => {
      render(
        item({
          showLabel: true,
          showHelpText: true,
          status: "error",
          helpText: "Pick a side",
          control: sideButtons(),
        }),
      );
      for (const name of ["Top", "Left"]) {
        const button = screen.getByRole("button", { name });
        expect(button.getAttribute("aria-invalid")).toBe("true");
        const id = button.getAttribute("aria-describedby");
        expect(document.getElementById(id ?? "")?.textContent).toBe("Pick a side");
      }
    });

    it("should leave an input undescribed while it has no message", () => {
      render(item({ showLabel: true, showHelpText: true }));
      expect(textbox("Line").getAttribute("aria-describedby")).toBeNull();
    });

    it("should keep the focused input of a labeled item", () => {
      expectFocusKept({ showLabel: true, showHelpText: true });
    });

    it("should keep the focused input of an item with no label", () => {
      expectFocusKept({ showHelpText: true });
    });
  });

  describe("in a control's popup", () => {
    const errored = (control: ReactElement): ReactElement =>
      item({
        showLabel: true,
        showHelpText: true,
        status: "error",
        helpText: "Bad",
        control,
      });

    it("should leave the search field of a select unmarked", () => {
      render(errored(ports()));
      fireEvent.click(screen.getByRole("button", { name: /ai1/ }));
      const search = screen.getByPlaceholderText("Search ports...");
      expect(search.getAttribute("aria-invalid")).toBeNull();
      expect(frame(search).className).not.toContain("lyra--status");
    });

    it("should leave the field of a time editor unmarked", () => {
      render(errored(<Input.TimeSpan value={1000} onChange={vi.fn()} />));
      fireEvent.click(byClass("lyra-time-editor__trigger"));
      expect(textbox().getAttribute("aria-invalid")).toBeNull();
    });

    it("should leave the fields of a color picker unmarked", () => {
      render(
        <Theming.Provider>
          {errored(<Color.Swatch value="#000000" onChange={vi.fn()} />)}
        </Theming.Provider>,
      );
      fireEvent.click(byClass("lyra-color-swatch"));
      expect(screen.getByLabelText("Hex").getAttribute("aria-invalid")).toBeNull();
    });
  });
});

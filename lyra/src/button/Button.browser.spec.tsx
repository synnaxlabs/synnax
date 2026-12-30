// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Button } from "@/button";
import type { Component } from "@/component";
import { CSS } from "@/css";
import { Flex } from "@/flex";
import { Icon } from "@/icon";
import type { Status } from "@/status";
import { computed, height, renderThemed, resolve } from "@/styletest";
import { Theming } from "@/theming";

const renderButton = async (
  props: Partial<Button.ButtonProps> = {},
): Promise<HTMLElement | SVGElement> =>
  (await renderThemed(<Button.Button {...props}>Save</Button.Button>))
    .getByRole("button")
    .element();

const background = (el: Element): string => computed(el, "background-color");
const border = (el: Element): string => computed(el, "border-top-color");

/** AA is the least contrast of normal text in WCAG level AA. */
const AA = 4.5;

/** Paints a computed color to read its bytes, as it can be a `color(srgb r g b)`. */
const paint = (css: string): color.Color => {
  const ctx = document.createElement("canvas").getContext("2d")!;
  ctx.fillStyle = css;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data;
  return color.construct([r, g, b]);
};

describe("Button", () => {
  describe("variants", () => {
    it.each([
      ["outlined", "--pluto-fill-rest", "--pluto-gray-l7"],
      ["filled", "--pluto-primary-z", "--pluto-primary-z"],
    ] as const)(
      "should paint an %s button from its rest tokens",
      async (variant, bg, bc) => {
        const el = await renderButton({ variant });
        expect(background(el)).toBe(resolve(`var(${bg})`));
        expect(border(el)).toBe(resolve(`var(${bc})`));
      },
    );

    it.each([
      ["outlined", "--pluto-fill-hover", "--pluto-gray-l8"],
      ["shadow", "--pluto-fill-hover", "--pluto-gray-l7"],
    ] as const)(
      "should paint a hovered %s button from its hover tokens",
      async (variant, bg, bc) => {
        const el = await renderButton({ variant });
        await userEvent.hover(el);
        expect(background(el)).toBe(resolve(`var(${bg})`));
        expect(border(el)).toBe(resolve(`var(${bc})`));
      },
    );

    it("should draw a shadow button with no box at rest", async () => {
      const el = await renderButton({ variant: "shadow" });
      expect(background(el)).toBe(resolve("transparent"));
      expect(border(el)).toBe(resolve("transparent"));
      expect(computed(el, "border-top-style")).toBe("solid");
    });

    it("should keep the box of an open shadow button", async () => {
      const el = await renderButton({ variant: "shadow", "aria-expanded": true });
      expect(background(el)).toBe(resolve("var(--pluto-fill-hover)"));
      expect(border(el)).toBe(resolve("var(--pluto-gray-l7)"));
    });

    it("should color only the text of a shadow button with a status", async () => {
      const el = await renderButton({ variant: "shadow", status: "error" });
      expect(computed(el, "color")).toBe(resolve("var(--pluto-error-p1)"));
      expect(border(el)).toBe(resolve("transparent"));
    });

    it("should leave a text button transparent and without a border", async () => {
      const el = await renderButton({ variant: "text" });
      expect(background(el)).toBe(resolve("transparent"));
      expect(computed(el, "border-top-style")).toBe("none");
    });

    it("should label a filled button with the text color on primary", async () => {
      const el = await renderButton({ variant: "filled" });
      expect(computed(el, "color")).toBe(resolve("var(--pluto-text-on-primary)"));
    });

    it("should label a filled warning button with the text color on warning", async () => {
      const el = await renderButton({ variant: "filled", status: "warning" });
      expect(computed(el, "color")).toBe(resolve("var(--pluto-text-on-warning)"));
    });

    it("should fill an error button with a red that its label reads on", async () => {
      const el = await renderButton({ variant: "filled", status: "error" });
      expect(background(el)).toBe(resolve("var(--pluto-error-m1)"));
    });

    describe.each([
      ["light", Theming.SYNNAX_LIGHT],
      ["dark", Theming.SYNNAX_DARK],
    ])("filled in the %s theme", (_, theme) => {
      it.each<[string, Status.Variant | undefined]>([
        ["primary", undefined],
        ["error", "error"],
        ["warning", "warning"],
      ])(
        "should darken the %s fill on hover and on press and keep the label readable",
        async (_, status) => {
          const { getByRole } = await render(
            <Theming.Provider theme={theme}>
              <Button.Button variant="filled" status={status}>
                Save
              </Button.Button>
            </Theming.Provider>,
          );
          const el = getByRole("button").element();
          const fills = [background(el)];
          await userEvent.hover(el);
          fills.push(background(el));
          expect(border(el)).toBe(background(el));
          fireEvent.mouseDown(el);
          await expect.poll(() => el.classList.contains(CSS.M("pressed"))).toBe(true);
          fills.push(background(el));
          expect(border(el)).toBe(background(el));
          const label = paint(computed(el, "color"));
          const [rest, hover, press] = fills.map(paint);
          const lightness = (c: color.Color): number => color.contrast(c, "#000000");
          expect(lightness(hover)).toBeLessThan(lightness(rest));
          expect(lightness(press)).toBeLessThan(lightness(hover));
          // The theme sets the primary fill at rest, not the button.
          const readable = status == null ? [hover, press] : [rest, hover, press];
          for (const fill of readable)
            expect(color.contrast(label, fill)).toBeGreaterThanOrEqual(AA);
        },
      );
    });
  });

  describe("disabled", () => {
    it("should keep its rest fill on hover", async () => {
      const el = await renderButton({ disabled: true });
      const rest = background(el);
      await userEvent.hover(el, { force: true });
      expect(background(el)).toBe(rest);
      expect(computed(el, "cursor")).toBe("not-allowed");
    });

    it("should dim its label", async () => {
      const el = await renderButton({ disabled: true });
      expect(computed(el, "color")).toBe(resolve("var(--pluto-text-disabled)"));
    });
  });

  describe("sizes", () => {
    it.each<Component.Size>(["tiny", "small", "medium", "large", "huge"])(
      "should be as tall as the %s height token",
      async (size) => {
        const el = await renderButton({ size });
        expect(height(el)).toBe(
          parseFloat(resolve(`var(--pluto-height-${size})`, "height")),
        );
      },
    );

    it("should be square when it holds only an icon", async () => {
      const { getByRole } = await renderThemed(
        <Button.Button aria-label="add">
          <Icon.Add />
        </Button.Button>,
      );
      const el = getByRole("button").element();
      const rect = el.getBoundingClientRect();
      expect(rect.width).toBe(rect.height);
    });
  });

  it("should draw its focus ring in the primary color", async () => {
    const el = await renderButton();
    // Safari's Tab key skips buttons, so a key press marks the focus as keyboard focus.
    await userEvent.keyboard("{Shift}");
    el.focus();
    expect(document.activeElement).toBe(el);
    expect(computed(el, "outline-color")).toBe(resolve("var(--pluto-primary-z)"));
    expect(computed(el, "outline-style")).toBe("solid");
  });

  it("should paint a glyph button's icon from the glyph colors", async () => {
    const { getByRole } = await renderThemed(
      <Button.Button variant="glyph" aria-label="close">
        <Icon.Close />
      </Button.Button>,
    );
    const el = getByRole("button").element();
    const icon = el.querySelector("svg")!;
    expect(computed(icon, "fill")).toBe(resolve("var(--pluto-gray-l9)"));
    await userEvent.hover(el);
    expect(computed(icon, "fill")).toBe(resolve("var(--pluto-gray-l11)"));
  });

  it("should never fill or border a glyph button", async () => {
    const el = await renderButton({ variant: "glyph" });
    expect(computed(el, "border-top-style")).toBe("none");
    await userEvent.hover(el);
    expect(background(el)).toBe(resolve("transparent"));
  });

  it("should rise above its packed neighbor while hovered", async () => {
    const { getByRole } = await renderThemed(
      <Flex.Box x pack>
        <Button.Button>First</Button.Button>
        <Button.Button>Second</Button.Button>
      </Flex.Box>,
    );
    const first = getByRole("button", { name: "First" }).element();
    const second = getByRole("button", { name: "Second" }).element();
    await userEvent.hover(first);
    expect(Number(computed(first, "z-index"))).toBeGreaterThan(
      Number(computed(second, "z-index")),
    );
  });

  it("should hide a reveal button until its container is hovered", async () => {
    const { getByRole, getByTestId } = await renderThemed(
      <Flex.Box className={CSS.M("reveals")} data-testid="host">
        <Button.Button reveal>Remove</Button.Button>
      </Flex.Box>,
    );
    const el = getByRole("button").element();
    expect(computed(el, "opacity")).toBe("0");
    await userEvent.hover(getByTestId("host"));
    expect(computed(el, "opacity")).toBe("1");
  });

  it("should not stay pressed when its Enter moves focus away", async () => {
    const { getByRole } = await renderThemed(
      <Flex.Box>
        <Button.Button onClick={() => document.getElementById("next")?.focus()}>
          Open
        </Button.Button>
        <input id="next" aria-label="Next" />
      </Flex.Box>,
    );
    const el = getByRole("button").element();
    (el as HTMLElement).focus();
    await userEvent.keyboard("{Enter}");
    expect(document.activeElement?.id).toBe("next");
    expect(el.classList.contains(CSS.M("pressed"))).toBe(false);
  });
});

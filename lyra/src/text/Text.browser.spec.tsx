// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { text } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Icon } from "@/icon";
import { computed, height, renderThemed, resolve, treatment } from "@/styletest";
import { Text } from "@/text";

const LEVELS: text.Level[] = ["h1", "h2", "h3", "h4", "h5", "p", "small", "tiny"];

describe("Text", () => {
  it.each(LEVELS)(
    "should set the type of a %s from its theme tokens",
    async (level) => {
      const { getByText } = await renderThemed(
        <Text.Text level={level}>Label</Text.Text>,
      );
      const el = getByText("Label").element();
      for (const [property, token] of [
        ["font-size", "size"],
        ["line-height", "line-height"],
        ["font-weight", "weight"],
      ])
        expect(computed(el, property), property).toBe(
          resolve(`var(--pluto-${level}-${token})`, property),
        );
    },
  );

  it("should give a link that is a button the look of a link", async () => {
    const { getByText } = await renderThemed(
      <>
        <Text.Text variant="link" href="#">
          Anchor
        </Text.Text>
        <Text.Text el="button" type="button" variant="link">
          Button
        </Text.Text>
      </>,
    );
    const anchor = getByText("Anchor").element();
    const button = getByText("Button").element();
    for (const property of [
      "color",
      "font-family",
      "font-size",
      "font-weight",
      "line-height",
      "padding-top",
      "border-top-width",
      "background-color",
      "cursor",
    ])
      expect(computed(button, property), property).toBe(computed(anchor, property));
  });

  it("should shrink the font size at each level from h1 to tiny", async () => {
    const { getByText } = await renderThemed(
      LEVELS.map((level) => (
        <Text.Text key={level} level={level}>
          {level}
        </Text.Text>
      )),
    );
    const sizes = LEVELS.map((level) =>
      parseFloat(computed(getByText(level, { exact: true }).element(), "font-size")),
    );
    for (let i = 1; i < sizes.length; i++) expect(sizes[i]).toBeLessThan(sizes[i - 1]);
  });

  it("should color text with the theme's text color", async () => {
    const { getByText } = await renderThemed(<Text.Text>Label</Text.Text>);
    const el = getByText("Label").element();
    expect(computed(el, "color")).toBe(resolve("var(--pluto-text-color)"));
  });

  it.each([
    [undefined, "prose"],
    ["numeric", "numeric"],
    ["code", "code"],
  ] as const)("should draw the %s variant as %s", async (variant, want) => {
    const { getByText } = await renderThemed(
      <Text.Text variant={variant}>Label</Text.Text>,
    );
    expect(treatment(getByText("Label").element())).toBe(want);
  });

  describe("fade", () => {
    it("should keep a gap between an icon and its label", async () => {
      const { getByText } = await renderThemed(
        <Text.Text overflow="fade">
          <Icon.Range />
          Label
        </Text.Text>,
      );
      const el = getByText("Label").element();
      const label = document.createRange();
      label.selectNode(el.lastChild as Node);
      const icon = el.querySelector("svg") as SVGElement;
      expect(label.getBoundingClientRect().left).toBeGreaterThan(
        icon.getBoundingClientRect().right,
      );
    });

    it("should clip a label wider than its box", async () => {
      const { getByText } = await renderThemed(
        <div style={{ width: "5rem" }}>
          <Text.Text overflow="fade">A label far wider than its box</Text.Text>
        </div>,
      );
      const el = getByText("A label far wider than its box").element();
      expect(computed(el, "overflow-x")).toBe("hidden");
      expect(el.scrollWidth).toBeGreaterThan(el.clientWidth);
    });
  });

  describe("line clamp", () => {
    it("should wrap a word wider than its box instead of clipping it", async () => {
      const word = "hot_fire_3_lox_tank_pressurization_second_attempt";
      const { getByText } = await renderThemed(
        <div style={{ width: "10rem" }}>
          <Text.Text lineClamp={2}>{word}</Text.Text>
        </div>,
      );
      const el = getByText(word).element();
      expect(el.scrollWidth).toBe(el.clientWidth);
      expect(el.scrollHeight).toBeGreaterThan(el.clientHeight);
    });
  });

  describe("flow", () => {
    const SENTENCE = (
      <div style={{ width: "40rem" }}>
        <Text.Text level="small" flow data-testid="sentence">
          The Core must start with the flag <Text.Code>--key-exchange=cnsa2</Text.Code>{" "}
          and then wrap.
        </Text.Text>
      </div>
    );

    it("should lay out a sentence as running text", async () => {
      const { getByTestId } = await renderThemed(SENTENCE);
      expect(computed(getByTestId("sentence").element(), "display")).toBe("block");
    });

    it("should keep a flex row without flow", async () => {
      const { getByText } = await renderThemed(<Text.Text>Label</Text.Text>);
      expect(computed(getByText("Label").element(), "display")).toBe("flex");
    });

    it("should give inline code the type of the text around it", async () => {
      const { getByTestId, getByRole, getByText } = await renderThemed(SENTENCE);
      const sentence = getByTestId("sentence").element();
      const code = getByRole("code").element();
      for (const property of ["font-size", "font-weight", "line-height"])
        expect(computed(code, property), property).toBe(computed(sentence, property));
      expect(computed(getByText("--key-exchange=cnsa2").element(), "font-family")).toBe(
        resolve("var(--pluto-code-font-family)", "font-family"),
      );
    });

    it("should wrap the words around inline code but keep the code whole", async () => {
      const { getByTestId, getByRole } = await renderThemed(SENTENCE);
      const sentence = getByTestId("sentence").element();
      const code = getByRole("code").element();
      const lineHeight = parseFloat(computed(sentence, "line-height"));
      expect(sentence.getBoundingClientRect().height).toBeGreaterThan(lineHeight);
      expect(code.getBoundingClientRect().height).toBeCloseTo(lineHeight, 0);
    });

    it("should break inline code that is longer than the line", async () => {
      const token = "--a-flag-far-longer-than-the-narrow-box-around-it=value";
      const { getByTestId, getByRole } = await renderThemed(
        <div style={{ width: "10rem" }}>
          <Text.Text level="small" flow data-testid="narrow">
            Set <Text.Code>{token}</Text.Code>.
          </Text.Text>
        </div>,
      );
      const box = getByTestId("narrow").element();
      const code = getByRole("code").element();
      expect(code.getBoundingClientRect().right).toBeLessThanOrEqual(
        box.getBoundingClientRect().right + 0.5,
      );
      expect(box.scrollWidth).toBe(box.clientWidth);
      const lineHeight = parseFloat(computed(box, "line-height"));
      const lines = code.getBoundingClientRect().height / lineHeight;
      expect(lines).toBeGreaterThan(1);
      expect(lines).toBeCloseTo(Math.round(lines), 2);
    });

    it.each(LEVELS)("should put inline code on the baseline of a %s", async (level) => {
      // The bottom of an empty inline block sits on the baseline.
      const mark = <i style={{ display: "inline-block" }} />;
      const { container } = await renderThemed(
        <Text.Text level={level} flow>
          Run {mark}
          <Text.Code>synnax {mark}start</Text.Code>.
        </Text.Text>,
      );
      const [text, code] = Array.from(
        container.querySelectorAll("i"),
        (el) => el.getBoundingClientRect().bottom,
      );
      expect(code).toBeCloseTo(text, 2);
    });

    it.each(LEVELS)(
      "should keep the height of a %s with inline code",
      async (level) => {
        const { getByTestId } = await renderThemed(
          <>
            <Text.Text level={level} flow data-testid="code">
              Run <Text.Code>synnax start</Text.Code>.
            </Text.Text>
            <Text.Text level={level} flow data-testid="plain">
              Run synnax start.
            </Text.Text>
          </>,
        );
        expect(height(getByTestId("code").element())).toBeCloseTo(
          height(getByTestId("plain").element()),
          2,
        );
      },
    );
  });
});

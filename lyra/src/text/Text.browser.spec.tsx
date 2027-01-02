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

/** @returns the box of the character at the index of the text of the element. */
const charRect = (el: Element, index: number): DOMRect => {
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  let rest = index;
  while (walker.nextNode() != null) {
    const node = walker.currentNode as globalThis.Text;
    if (rest >= node.length) {
      rest -= node.length;
      continue;
    }
    const range = document.createRange();
    range.setStart(node, rest);
    range.setEnd(node, rest + 1);
    // A character that starts a line can also have an empty box at the end of the last.
    return Array.from(range.getClientRects()).at(-1)!;
  }
  throw new Error(`no character at ${index}`);
};

/** @returns the line, from 0, of each character of the text in the element. */
const linesOf = (el: Element, text: string): number[] => {
  const start = el.textContent.indexOf(text);
  if (start === -1) throw new Error(`no text ${text}`);
  const { top } = el.getBoundingClientRect();
  const lineHeight = parseFloat(computed(el, "line-height"));
  return Array.from(text, (_, i) => {
    const rect = charRect(el, start + i);
    return Math.floor((rect.top + rect.height / 2 - top) / lineHeight);
  });
};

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

    const PATH =
      "/Library/Synnax Core/certificates/station-one/ca-certificate-2026.pem";
    const NOTIFICATION_WIDTH = 236;

    const Sentence = ({ token, after }: { token: string; after: string }) => (
      <Text.Text level="small" flow>
        Run or read the code <Text.Code>{token}</Text.Code>
        {after}
      </Text.Text>
    );

    const renderAtWidths = async (token: string, after: string, from: number) => {
      // Each width breaks the sentences at other places.
      const widths = Array.from({ length: 60 }, (_, i) => from + i * 3);
      const { container } = await renderThemed(
        widths.map((width) => (
          <div key={width} style={{ width }}>
            <Sentence token={token} after={after} />
          </div>
        )),
      );
      return Array.from(container.querySelectorAll(".lyra-text"));
    };

    // Glyph widths differ between platforms, so a spec that needs a break at the token
    // starts at the measured width of the token.
    const measureToken = async (token: string) => {
      const { getByRole, unmount } = await renderThemed(
        <div style={{ width: "max-content" }}>
          <Sentence token={token} after="" />
        </div>,
      );
      // The code font loads each script on first use, which changes the width.
      const family = resolve("var(--pluto-code-font-family)", "font-family");
      await document.fonts.load(`1em ${family}`, token);
      const { width } = getByRole("code").element().getBoundingClientRect();
      await unmount();
      return Math.ceil(width);
    };

    it.each([
      "synnax cert code",
      "--key-exchange=cnsa2",
      "synnax start --insecure",
      "/var/log/synnax/core/driver.log",
      "C:\\Users\\田中太郎\\synnax\\ca.pem",
      "/Users/Nguyễn/Tải xuống/ca.pem",
      "/Users/Nguyễn/Tải xuống/ca.pem".normalize("NFD"),
      "/Users/김민준/바탕화면/ca.pem".normalize("NFD"),
    ])("should move %s to the next line whole", async (token) => {
      const starts = new Set<number>();
      const from = await measureToken(token);
      for (const el of await renderAtWidths(token, ". Then go on.", from)) {
        const lines = linesOf(el, `${token}.`);
        const stop = lines.pop();
        expect(new Set(lines).size).toBe(1);
        starts.add(lines[0]);
        // The full stop leaves the token only when the line has no room for it.
        if (stop === lines[0]) continue;
        const { right } = el.querySelector("code")!.getBoundingClientRect();
        const { width } = charRect(
          el,
          el.textContent.indexOf(`${token}.`) + token.length,
        );
        expect(el.getBoundingClientRect().right - right).toBeLessThan(width + 0.5);
      }
      expect(starts).toContain(0);
      expect(starts.size).toBeGreaterThan(1);
    });

    it("should break a short token inside a box narrower than the token", async () => {
      const { getByTestId } = await renderThemed(
        <div style={{ width: 120 }}>
          <Text.Text level="small" flow data-testid="narrow">
            Run <Text.Code>synnax start --insecure</Text.Code>.
          </Text.Text>
        </div>,
      );
      const el = getByTestId("narrow").element();
      expect(new Set(linesOf(el, "synnax start --insecure")).size).toBeGreaterThan(1);
      expect(el.scrollWidth).toBe(el.clientWidth);
    });

    it.each([
      "/var/log/synnax/core/driver.log.1",
      "D:\\データ\\シナックス\\試験\\証明書\\ca-2026.pem",
    ])("should go on directly after %s in a notification", async (path) => {
      const { getByTestId } = await renderThemed(
        <div style={{ width: NOTIFICATION_WIDTH }}>
          <Text.Text level="small" flow data-testid="toast">
            Read <Text.Code>{path}</Text.Code>.
          </Text.Text>
        </div>,
      );
      const lines = linesOf(getByTestId("toast").element(), `${path}.`);
      expect(lines[lines.length - 1]).toBe(lines[lines.length - 2]);
    });

    it("should wrap a path longer than the line and go on directly after it", async () => {
      for (const el of await renderAtWidths(
        PATH,
        ". Set the variable.",
        NOTIFICATION_WIDTH,
      )) {
        const lines = linesOf(el, `${PATH}.`);
        expect(lines[lines.length - 2]).toBeGreaterThan(lines[0]);
        expect(lines[lines.length - 1]).toBe(lines[lines.length - 2]);
        expect(el.scrollWidth).toBe(el.clientWidth);
        const count = height(el) / parseFloat(computed(el, "line-height"));
        expect(count).toBeCloseTo(Math.round(count), 2);
      }
    });

    it("should leave no line empty before a path with a long name", async () => {
      const path = `/Volumes/${"a_name_".repeat(10)}/Synnax Core`;
      for (const el of await renderAtWidths(
        path,
        " while it records.",
        NOTIFICATION_WIDTH,
      )) {
        const lines = new Set(linesOf(el, el.textContent));
        expect(lines.size).toBe(
          Math.round(height(el) / parseFloat(computed(el, "line-height"))),
        );
      }
    });

    it.each([
      "--key-exchange=cnsa2",
      "synnax start --listen localhost:9090 --insecure",
    ])(
      "should keep a sentence with %s on one line in a box that fits it",
      async (token) => {
        const { getByTestId } = await renderThemed(
          <div style={{ width: 900 }}>
            <Text.Text
              level="small"
              flow
              data-testid="fit"
              style={{ width: "max-content", maxWidth: "150rem" }}
            >
              The Core must start with <Text.Code>{token}</Text.Code>.
            </Text.Text>
          </div>,
        );
        const el = getByTestId("fit").element();
        expect(height(el)).toBeCloseTo(parseFloat(computed(el, "line-height")), 2);
      },
    );

    it("should break a word longer than the line inside its box", async () => {
      const [el] = await renderAtWidths("a".repeat(80), ".", NOTIFICATION_WIDTH);
      const lines = linesOf(el, "a".repeat(80));
      expect(lines[lines.length - 1]).toBeGreaterThan(lines[0]);
      expect(el.scrollWidth).toBe(el.clientWidth);
    });

    it("should size a box around inline code to its text", async () => {
      const { getByTestId } = await renderThemed(
        <div style={{ display: "flex" }}>
          <Text.Text level="small" flow data-testid="code">
            <Text.Code>synnax start</Text.Code>
          </Text.Text>
          <Text.Text level="small" flow data-testid="plain">
            <span style={{ fontFamily: "var(--pluto-code-font-family)" }}>
              synnax start
            </span>
          </Text.Text>
        </div>,
      );
      const width = (id: string): number =>
        getByTestId(id).element().getBoundingClientRect().width;
      expect(width("code")).toBeCloseTo(width("plain"), 1);
    });

    it.each(LEVELS)("should put inline code on the baseline of a %s", async (level) => {
      // The bottom of an empty inline block sits on the baseline.
      const { container, getByText } = await renderThemed(
        <Text.Text level={level} flow>
          Run <i style={{ display: "inline-block" }} />
          <Text.Code>synnax start</Text.Code>.
        </Text.Text>,
      );
      const mark = document.createElement("i");
      mark.style.display = "inline-block";
      getByText("synnax start").element().append(mark);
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

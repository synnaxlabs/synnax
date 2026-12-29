// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Arc } from "@/arc";
import { Code } from "@/code";

// Monaco loads its whole runtime on the first colored block of the page.
const MONACO_TIMEOUT = 60_000;

const LANGUAGES = [Arc.LANGUAGE];

const Colorized = ({ code }: { code: string }): ReactElement => {
  const html = Code.useColorized(code, Arc.NAME);
  if (html == null) return <pre>{code}</pre>;
  return <pre dangerouslySetInnerHTML={{ __html: html }} />;
};

const render = (code: string, theme = Theming.SYNNAX_LIGHT): ReactElement => (
  <Theming.Provider theme={theme}>
    <Code.Provider languages={LANGUAGES}>
      <Colorized code={code} />
    </Code.Provider>
  </Theming.Provider>
);

const tokens = (): HTMLSpanElement[] =>
  Array.from(document.querySelectorAll<HTMLSpanElement>("pre span[class]"));

const text = (): string =>
  tokens()
    .map((t) => t.textContent)
    .join("");

describe("Code.useColorized", () => {
  it(
    "should color the tokens of the code as an editor of its language does",
    async () => {
      await renderThemed(render("pressure := 1"));
      await expect
        .poll(() => tokens().length, { timeout: MONACO_TIMEOUT })
        .toBeGreaterThan(1);
      expect(text()).toBe("pressure := 1");
      const colors = new Set(tokens().map((t) => computed(t, "color")));
      expect(colors.size).toBeGreaterThan(1);
    },
    MONACO_TIMEOUT,
  );

  it(
    "should keep the spaces where a line can wrap",
    async () => {
      const { container } = await renderThemed(
        <div style={{ width: 60, whiteSpace: "pre-wrap" }}>
          {render("a := b + c + d")}
        </div>,
      );
      await expect
        .poll(() => tokens().length, { timeout: MONACO_TIMEOUT })
        .toBeGreaterThan(1);
      expect(container.textContent).not.toContain("\u00a0");
    },
    MONACO_TIMEOUT,
  );

  it(
    "should take the colors of the new theme when the theme changes",
    async () => {
      const palette = Arc.LANGUAGE.theme!.semanticTokenColors!;
      // Brackets and spaces take the text color of the page, not one of the theme.
      const colors = (): string[] =>
        tokens()
          .filter((t) => /[\w>]/.test(t.textContent))
          .map((t) => computed(t, "color"));
      const expected = ({ keyword, variable, operator, number }: typeof palette.dark) =>
        [keyword, variable, operator, number, keyword, number].map((c) => resolve(c));
      const code = "if pressure > 1 { return 2 }";
      const { rerender } = await renderThemed(render(code));
      await expect
        .poll(colors, { timeout: MONACO_TIMEOUT })
        .toEqual(expected(palette.light));
      await rerender(render(code, Theming.SYNNAX_DARK));
      // Monaco loads a theme on its first use, and the code keeps its old colors until
      // then.
      await expect
        .poll(colors, { timeout: MONACO_TIMEOUT })
        .toEqual(expected(palette.dark));
    },
    MONACO_TIMEOUT,
  );

  it(
    "should color the code again when it changes",
    async () => {
      const { rerender } = await renderThemed(render("pressure := 1"));
      await expect
        .poll(() => tokens().length, { timeout: MONACO_TIMEOUT })
        .toBeGreaterThan(1);
      await rerender(render("flow := 2"));
      await expect.poll(text).toBe("flow := 2");
    },
    MONACO_TIMEOUT,
  );
});

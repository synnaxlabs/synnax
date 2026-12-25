// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, renderThemed } from "@synnaxlabs/lyra/styletest";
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
      const code = "if pressure > 1 { return 2 }";
      const colors = (): string[] => tokens().map((t) => computed(t, "color"));
      const { rerender } = await renderThemed(render(code));
      await expect
        .poll(() => new Set(colors()).size, { timeout: MONACO_TIMEOUT })
        .toBeGreaterThan(1);
      const light = colors();
      await rerender(render(code, Theming.SYNNAX_DARK));
      await expect.poll(colors).not.toEqual(light);
      // Monaco changes its theme over several tasks, so code colored too early stays
      // wrong. Code colored now that the theme is at rest shows the true colors.
      await new Promise((resolve) => setTimeout(resolve, 500));
      const changed = colors();
      await rerender(render("a", Theming.SYNNAX_DARK));
      await expect.poll(text).toBe("a");
      await rerender(render(code, Theming.SYNNAX_DARK));
      await expect.poll(text).toBe(code);
      expect(changed).toEqual(colors());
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

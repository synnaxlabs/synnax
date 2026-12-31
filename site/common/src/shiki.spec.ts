// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { grammar, tokens } from "@synnaxlabs/arc";
import { createHighlighter } from "shiki";
import { describe, expect, it } from "vitest";

import { highlighter, symbols, theme } from "./shiki";

const color = ({ light, dark }: { light: string; dark: string }): string =>
  `light-dark(${light}, ${dark})`;

const ARC = `sequence main {
  stage press {
    valve_cmd = true
  }
  pressure > 100.0 => stage vent
  time.interval -> pressure
}`;

describe("shiki", () => {
  describe("highlighter", () => {
    it("should color Arc code with the Console palette", async () => {
      const render = await highlighter([grammar]);
      const html = render(ARC, "arc");
      expect(html).toContain(`color:${color(tokens.keyword)}`);
      expect(html).toContain(`color:${color(tokens.edgeConditional)}`);
      expect(html).toContain(`color:${color(tokens.edgeContinuous)}`);
    });

    it("should color a declaration's name, inputs, and triggers", async () => {
      const render = await highlighter([grammar]);
      const html = render("func scale(factor f64) {value f64} f64 {}", "arc");
      expect(html).toContain(`color:${color(tokens.function)}"> scale</span>`);
      expect(html).toContain(`color:${color(tokens.variable)}">factor</span>`);
      expect(html).toContain(`color:${color(tokens.variable)}">value</span>`);
      expect(html).toContain(`color:${color(tokens.type)}"> f64</span>`);
    });

    it("should color the name and parameters of a sequence", async () => {
      const render = await highlighter([grammar]);
      const html = render("sequence fill(limit f32, valve chan u8) {}", "arc");
      expect(html).toContain(`color:${color(tokens.keyword)}">sequence</span>`);
      expect(html).toContain(`color:${color(tokens.sequence)}"> fill</span>`);
      expect(html).toContain(`color:${color(tokens.variable)}">limit</span>`);
      expect(html).toContain(`color:${color(tokens.type)}"> chan</span>`);
    });

    it("should color a flow call and its named input", async () => {
      const render = await highlighter([grammar]);
      const html = render("sensor -> scale(factor=2.0) -> out", "arc");
      expect(html).toContain(`color:${color(tokens.function)}"> scale</span>`);
      expect(html).toContain(`color:${color(tokens.variable)}">factor=</span>`);
      expect(html).toContain(`color:${color(tokens.number)}">2.0</span>`);
    });

    it("should color a builtin call", async () => {
      const render = await highlighter([grammar]);
      const html = render("time.wait(2s)", "arc");
      expect(html).toContain(`color:${color(tokens.namespace)}">time</span>`);
      expect(html).toContain(`color:${color(tokens.function)}">wait</span>`);
    });

    it("should color for as a function after a module name", async () => {
      const render = await highlighter([grammar]);
      const html = render("x -> stable.for(duration=1s)\nstage hold {}", "arc");
      expect(html).toContain(`color:${color(tokens.function)}">for</span>`);
      expect(html).toContain(`color:${color(tokens.keyword)}">stage</span>`);
    });

    it("should color for as a keyword at the start of a loop", async () => {
      const html = (await highlighter([grammar]))("for i in range(3) {}", "arc");
      expect(html).toContain(`color:${color(tokens.keyword)}">for</span>`);
    });

    it.each([
      ["a flow", "'stand_a.Stand A.pt-01' -> out", "'stand_a.Stand A.pt-01'"],
      ["an expression", "x = 2 * 'Stand A.pt'", "'Stand A.pt'"],
      ["a for statement", "for i in range('Stand A.pt') {}", "'Stand A.pt'"],
      ["a placeholder", `x = f"{'Stand A.pt'} psi"`, "'Stand A.pt'"],
    ])("should color a channel path in quotes in %s", async (_, code, path) => {
      const html = (await highlighter([grammar]))(code, "arc");
      const span = `color:${color(tokens.channel)}">`;
      const at = html.indexOf(span);
      expect(at).toBeGreaterThan(-1);
      expect(html.slice(at + span.length).replaceAll("&#39;", "'")).toMatch(
        new RegExp(`^ ?${path}</span>`),
      );
    });

    it("should end an unclosed channel path at the end of its line", async () => {
      const html = (await highlighter([grammar]))("x = 'Stand A\nreturn 1.0", "arc");
      expect(html).toContain(`color:${color(tokens.keyword)}">return</span>`);
    });

    it.each(["// Note", "/* Note */"])(
      "should color the Arc comment %s with the Console palette",
      async (code) => {
        const html = (await highlighter([grammar]))(code, "arc");
        expect(html).toContain(`color:${color(tokens.comment)}">${code}</span>`);
      },
    );

    it("should leave the comments of other languages to CSS", async () => {
      const html = (await highlighter(["python"]))("# Note", "python");
      expect(html).toContain('color:var(--astro-code-token-comment)"># Note</span>');
    });

    it("should leave other languages on the CSS variable theme", async () => {
      const render = await highlighter(["python"]);
      const html = render("def f():\n    return 1", "python");
      expect(html).toContain('color:var(--astro-code-token-keyword)">def</span>');
    });
  });

  describe("symbols", () => {
    const render = async (code: string, meta: string): Promise<string> => {
      const h = await createHighlighter({ themes: [theme], langs: [grammar] });
      return h.codeToHtml(code, {
        lang: "arc",
        theme,
        meta: { __raw: meta },
        transformers: [symbols],
      });
    };

    const span = (name: string, color: string): string =>
      `<span style="color:${color}">${name}</span>`;

    it("should color declared channels and bodies", async () => {
      const html = await render(
        "a = pressure_1\nstage main {}",
        'channels="pressure_1" bodies="main"',
      );
      expect(html).toContain(span("pressure_1", color(tokens.channel)));
      expect(html).toContain(span("main", color(tokens.sequence)));
    });

    it("should leave undeclared identifiers as variables", async () => {
      const html = await render("a = pressure_1", 'channels="other"');
      // Shiki merges same-colored runs, so the name arrives with its leading space.
      expect(html).toContain(`color:${color(tokens.variable)}"> pressure_1</span>`);
    });

    it("should not recolor a declared name inside a string", async () => {
      const html = await render('a = "pressure_1"', 'channels="pressure_1"');
      expect(html).not.toContain(span("pressure_1", color(tokens.channel)));
    });
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { Text } from "@/components/text";

const Heading = Text.factory({ level: "h2", includeAnchor: true });

/** The WCAG relative luminance of a computed color, painted to read its sRGB bytes. */
const luminance = (color: string): number => {
  const ctx = new OffscreenCanvas(1, 1).getContext("2d")!;
  ctx.fillStyle = color;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b] = [...ctx.getImageData(0, 0, 1, 1).data].map((byte) => {
    const c = byte / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};

const contrast = (a: string, b: string): number => {
  const [dark, light] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (light + 0.05) / (dark + 0.05);
};

describe("base styles", () => {
  it.each(["l0", "l1", "l2"])(
    "should keep muted text readable on %s",
    async (level) => {
      const { container } = await render(
        <p
          style={{
            color: "var(--pluto-gray-l8)",
            background: `var(--pluto-gray-${level})`,
          }}
        >
          Muted
        </p>,
      );
      const { color, backgroundColor } = getComputedStyle(
        container.querySelector("p")!,
      );
      expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
    },
  );

  describe.each(["light", "dark"])("code in %s", (scheme) => {
    // The code block of each theme. The gray steps follow the system, not the element.
    const surface = scheme === "light" ? "#f6f7f9" : "#0a0b0d";

    it.each(["string", "string-expression", "function", "keyword"])(
      "should keep a %s readable",
      async (token) => {
        const color = `var(--astro-code-token-${token})`;
        const { container } = await render(
          <code style={{ colorScheme: scheme }}>
            <span style={{ color }}>x</span>
          </code>,
        );
        const span = getComputedStyle(container.querySelector("span")!);
        expect(contrast(span.color, surface)).toBeGreaterThanOrEqual(4.5);
      },
    );
  });

  it("should show the link of a heading while it has the focus", async () => {
    const { container } = await render(
      <article>
        <Heading id="errors">Errors</Heading>
      </article>,
    );
    const link = container.querySelector<HTMLElement>(".heading-anchor")!;
    link.style.transition = "none";
    expect(getComputedStyle(link).opacity).toBe("0");
    link.focus({ focusVisible: true });
    expect(getComputedStyle(link).opacity).toBe("1");
  });

  it("should underline a link in text, but not a link with its own look", async () => {
    const { container } = await render(
      <main>
        <p>
          See <a href="#plain">the guide</a> or{" "}
          <a className="docs-cta" href="#cta">
            start
          </a>
        </p>
      </main>,
    );
    const line = (href: string): string =>
      getComputedStyle(container.querySelector(`[href="${href}"]`)!).textDecorationLine;
    expect(line("#plain")).toBe("underline");
    expect(line("#cta")).toBe("none");
  });
});

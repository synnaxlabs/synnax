// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { Text } from "@synnaxlabs/site-common/text";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { contrast } from "@/testutil/contrast";

const Heading = Text.factory({ level: "h2", includeAnchor: true });

describe("base styles", () => {
  it.each(["l0", "l1", "l2"])(
    "should keep muted text readable on %s",
    async (level) => {
      const { container } = await render(
        <p
          style={{
            color: "var(--site-muted-color)",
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

  it("should leave the border step of the gray lighter than muted text", async () => {
    const { container } = await render(
      <>
        <p style={{ color: "var(--pluto-gray-l8)" }}>Border</p>
        <p style={{ color: "var(--site-muted-color)" }}>Muted</p>
      </>,
    );
    const [border, muted] = [...container.querySelectorAll("p")].map((el) =>
      contrast(getComputedStyle(el).color, "#ffffff"),
    );
    expect(border).toBeLessThan(muted);
  });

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

  it("should draw a pair such as -> in code as two characters", async () => {
    const { container } = await render(
      <p>
        <code>-&gt;</code> <code>ab</code>
      </p>,
    );
    await document.fonts.load('1em "Geist Mono"', "->ab");
    const [pair, plain] = [...container.querySelectorAll("code")];
    expect(getComputedStyle(pair).fontFeatureSettings).toContain('"liga" 0');
    expect(pair.getBoundingClientRect().width).toBeCloseTo(
      plain.getBoundingClientRect().width,
    );
  });

  it("should keep a comment in code readable", async () => {
    const { container } = await render(
      <pre style={{ background: "var(--pluto-gray-l1)" }}>
        <span style={{ color: "var(--astro-code-token-comment)" }}># Note</span>
      </pre>,
    );
    const { color } = getComputedStyle(container.querySelector("span")!);
    const { backgroundColor } = getComputedStyle(container.querySelector("pre")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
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

  it("should underline a link in every kind of text", async () => {
    const { container } = await render(
      <>
        <main>
          <table>
            <tbody>
              <tr>
                <td>
                  {/* The table component wraps the content of each cell. */}
                  <span>
                    See <a href="#cell">the guide</a>
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
          <figure>
            <figcaption>
              From <a href="#caption">the guide</a>
            </figcaption>
          </figure>
          <dl>
            <dt>Cause</dt>
            <dd>
              See <a href="#description">the guide</a>
            </dd>
          </dl>
          <p>
            <strong>
              See <a href="#bold">the guide</a>
            </strong>
            <em>
              See <a href="#italic">the guide</a>
            </em>
          </p>
        </main>
        {/* The cookie notice is outside the content of the page. */}
        <small className="consent-description">
          See <a href="#consent">the policy</a>
        </small>
      </>,
    );
    const plain = [...container.querySelectorAll("a")]
      .filter((link) => getComputedStyle(link).textDecorationLine !== "underline")
      .map((link) => link.hash);
    expect(plain).toEqual([]);
  });
});

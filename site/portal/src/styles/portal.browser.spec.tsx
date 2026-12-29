// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";
import "@/styles/portal.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { color } from "@synnaxlabs/x";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { commands, userEvent } from "vitest/browser";

import { Panel } from "@/ui/Panel";

declare module "vitest/browser" {
  interface BrowserCommands {
    emulateColorScheme: (scheme: "light" | "dark") => Promise<void>;
  }
}

/** AA is the least contrast of normal text in WCAG level AA. */
const AA = 4.5;

const CLEAR = "rgba(0, 0, 0, 0)";

const backgroundOf = (el: Element | null): string => {
  if (el == null) throw new Error("nothing behind the text has a color");
  const { backgroundColor } = getComputedStyle(el);
  return backgroundColor === CLEAR ? backgroundOf(el.parentElement) : backgroundColor;
};

const TEXT: Record<string, () => ReactElement> = {
  "filled button": () => <Button.Button variant="filled">Sample</Button.Button>,
  "confirm button": () => (
    <Button.Button variant="filled" status="error" className="portal-confirm">
      Sample
    </Button.Button>
  ),
  "outlined error button": () => (
    <Button.Button variant="outlined" status="error" className="portal-error">
      Sample
    </Button.Button>
  ),
  "text error button": () => (
    <Button.Button variant="text" status="error" className="portal-error">
      Sample
    </Button.Button>
  ),
  "error text": () => (
    <Text.Text status="error" className="portal-error">
      Sample
    </Text.Text>
  ),
  "field error in a modal": () => (
    <div className="portal-modal">
      <Input.Item label="Name" status="error" helpText="Sample">
        <Input.Text value="" onChange={() => {}} />
      </Input.Item>
    </div>
  ),
  "warning text": () => (
    <Text.Text status="warning" className="portal-seats-taken">
      Sample
    </Text.Text>
  ),
  placeholder: () => (
    <Input.Text value="" onChange={() => {}} placeholder={<>Sample</>} />
  ),
};

/** Browsers report a mixed color as `color(srgb r g b)`, from 0 to 1. */
const parse = (css: string): color.Color => {
  if (!css.startsWith("color(srgb ")) return color.construct(css);
  const [r, g, b] = (css.match(/[\d.]+/g) ?? []).map((v) =>
    Math.round(Number(v) * 255),
  );
  return color.construct([r, g, b]);
};

const contrastOf = (text: HTMLElement): number => {
  const back = parse(backgroundOf(text));
  const front = parse(getComputedStyle(text).color);
  return color.contrast(color.over(front, back, color.opacity(front)), back);
};

const fillOf = (el: HTMLElement): string => getComputedStyle(el).backgroundColor;

describe.each(["light", "dark"] as const)("portal.css in the %s theme", (scheme) => {
  beforeEach(async () => await commands.emulateColorScheme(scheme));
  afterEach(cleanup);

  it.each(Object.entries(TEXT))(
    "should give a %s on a panel a contrast of 4.5:1",
    (_, sample) => {
      render(<Panel>{sample()}</Panel>);
      expect(contrastOf(screen.getByText("Sample"))).toBeGreaterThanOrEqual(AA);
    },
  );

  it("should give a link on the page a contrast of 4.5:1", () => {
    render(
      <Text.Text variant="link" className="portal-link" href="/">
        Sample
      </Text.Text>,
    );
    expect(contrastOf(screen.getByText("Sample"))).toBeGreaterThanOrEqual(AA);
  });

  it("should move the fill of a confirm button on hover and again on press", async () => {
    render(
      <Panel>
        <Button.Button
          variant="filled"
          status="error"
          className="portal-confirm"
          style={{ transition: "none" }}
          onClickDelay={1000}
        >
          Sample
        </Button.Button>
      </Panel>,
    );
    const button = screen.getByRole("button");
    // The pointer stays where the last spec left it.
    await userEvent.unhover(button);
    const rest = fillOf(button);
    await userEvent.hover(button);
    const hover = fillOf(button);
    expect(contrastOf(button)).toBeGreaterThanOrEqual(AA);
    fireEvent.mouseDown(button);
    const press = fillOf(button);
    expect(contrastOf(button)).toBeGreaterThanOrEqual(AA);
    expect(new Set([rest, hover, press]).size).toBe(3);
  });

  it.each([
    ["the fill of a filled button", { variant: "filled" }, "backgroundColor"],
    [
      "the border of an outlined error button",
      { variant: "outlined", status: "error", className: "portal-error" },
      "borderTopColor",
    ],
  ] as const)("should move %s on hover and again on press", async (_, props, color) => {
    render(
      <Button.Button {...props} style={{ transition: "none" }}>
        Sample
      </Button.Button>,
    );
    const button = screen.getByRole("button");
    // The pointer stays where the last spec left it.
    await userEvent.unhover(button);
    const rest = getComputedStyle(button)[color];
    await userEvent.hover(button);
    const hover = getComputedStyle(button)[color];
    fireEvent.mouseDown(button);
    const press = getComputedStyle(button)[color];
    expect(new Set([rest, hover, press]).size).toBe(3);
  });
});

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
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, describe, expect, it } from "vitest";

import { Panel } from "@/ui/Panel";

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
    <Button.Button variant="outlined" status="error">
      Sample
    </Button.Button>
  ),
  "text error button": () => (
    <Button.Button variant="text" status="error">
      Sample
    </Button.Button>
  ),
  "error text": () => <Text.Text status="error">Sample</Text.Text>,
  "warning text": () => (
    <Text.Text status="warning" className="portal-seats-taken">
      Sample
    </Text.Text>
  ),
  placeholder: () => (
    <Input.Text value="" onChange={() => {}} placeholder={<>Sample</>} />
  ),
};

const contrastOf = (text: HTMLElement): number =>
  color.contrast(getComputedStyle(text).color, backgroundOf(text));

describe("portal.css", () => {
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
      <Text.Text variant="link" href="/">
        Sample
      </Text.Text>,
    );
    expect(contrastOf(screen.getByText("Sample"))).toBeGreaterThanOrEqual(AA);
  });
});

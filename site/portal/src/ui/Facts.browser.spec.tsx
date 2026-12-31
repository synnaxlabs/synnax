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

import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Fact, Facts } from "@/ui/Facts";
import { Root } from "@/ui/Root";

const KEY = "0f2c6a7e-6b1a-4c1d-9c3e-1f1f0b7a2d11";
const EMAIL = "a.very.long.address.that.does.not.fit@mail.example.com";

const renderFacts = async (width: number): Promise<void> => {
  await page.viewport(width, 844);
  render(
    <Root>
      <Facts>
        <Fact label="Edition" value="Enterprise" />
        <Fact label="Email" value={EMAIL} />
        <Fact label="Channels" value="Unlimited" />
        <Fact label="Machines" value="2 of 4" />
        <Fact label="Key" value={KEY} copyLabel="Copy license key" />
      </Facts>
    </Root>,
  );
};

const box = (text: string): DOMRect => screen.getByText(text).getBoundingClientRect();

const isCut = (text: string): boolean => {
  const el = screen.getByText(text);
  return el.scrollWidth > el.clientWidth;
};

const copyButton = (): HTMLElement =>
  screen.getByRole("button", { name: "Copy license key" });

describe("Facts", () => {
  afterEach(cleanup);

  describe("on a computer", () => {
    it("should show a cut key in full on hover", async () => {
      await renderFacts(1000);
      expect(isCut(KEY)).toBe(true);
      await userEvent.hover(screen.getByText(KEY));
      expect((await screen.findByRole("tooltip")).textContent).toBe(KEY);
    });

    it("should keep a value with a copy button in line with the others", async () => {
      await renderFacts(1000);
      const plain = box("2 of 4");
      const key = box(KEY);
      expect(key.top).toBeCloseTo(plain.top, 0);
      expect(key.height).toBe(plain.height);
      expect(key.left).toBe(box("Key").left);
    });
  });

  describe("on a phone", () => {
    it.each([320, 390])("should cut no value at %i px", async (width) => {
      await renderFacts(width);
      expect(isCut(EMAIL)).toBe(false);
      expect(isCut(KEY)).toBe(false);
    });

    it("should show a key on one line, clear of its copy button", async () => {
      await renderFacts(390);
      expect(box(KEY).height).toBe(box("2 of 4").height);
      expect(box(KEY).right).toBeLessThan(copyButton().getBoundingClientRect().left);
    });
  });

  describe("copy", () => {
    it.each([390, 1000])(
      "should copy the full key in one press at %i px",
      async (w) => {
        const writeText = stubClipboardWriteText();
        await renderFacts(w);
        await userEvent.click(copyButton());
        await waitFor(() => expect(writeText).toHaveBeenCalledExactlyOnceWith(KEY));
      },
    );

    it("should copy the full key from the keyboard", async () => {
      const writeText = stubClipboardWriteText();
      await renderFacts(1000);
      copyButton().focus();
      await userEvent.keyboard("{Enter}");
      await waitFor(() => expect(writeText).toHaveBeenCalledExactlyOnceWith(KEY));
    });

    it("should show a button only beside a value that names one", async () => {
      await renderFacts(1000);
      expect(screen.getAllByRole("button")).toEqual([copyButton()]);
    });
  });
});

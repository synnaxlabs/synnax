// Copyright 2027 Synnax Labs, Inc.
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
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Fact, Facts } from "@/ui/Facts";
import { Root } from "@/ui/Root";

const KEY = "0f2c6a7e-6b1a-4c1d-9c3e-1f1f0b7a2d11";
const EMAIL = "ada.montgomery@mail.example.com";
const NAME = "Alexandria Montgomery-Fitzgerald of the north building";

const renderFacts = async (width: number): Promise<void> => {
  await page.viewport(width, 844);
  render(
    <Root>
      <section className="portal">
        <Facts>
          <Fact label="Edition" value="Enterprise" />
          <Fact label="Name" value={NAME} />
          <Fact label="Email" value={EMAIL} long />
          <Fact label="Channels" value="Unlimited" />
          <Fact label="Key" value={KEY} long copyLabel="Copy license key" />
          <Fact label="Machines" value="2 of 4" />
        </Facts>
      </section>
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
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  describe("on a computer", () => {
    it("should show a cut value in full on hover", async () => {
      await renderFacts(1000);
      expect(isCut(NAME)).toBe(true);
      vi.useFakeTimers();
      fireEvent.pointerOver(screen.getByText(NAME));
      expect(screen.queryByRole("tooltip")).toBeNull();
      act(() => {
        vi.runOnlyPendingTimers();
      });
      expect(screen.getByRole("tooltip").textContent).toBe(NAME);
    });

    it("should keep a value with a copy button in line with the others", async () => {
      await renderFacts(1000);
      const key = box(KEY);
      const plain = box("2 of 4");
      expect(key.top - box("Key").top).toBeCloseTo(plain.top - box("Machines").top, 0);
      expect(key.height).toBe(plain.height);
      expect(key.left).toBe(box("Key").left);
    });
  });

  it("should wrap a long value that is wider than two columns", async () => {
    await page.viewport(1440, 844);
    const email = "alexandria.montgomery-fitzgerald@propulsion.mail.example.com";
    render(
      <Root>
        <section className="portal">
          <Facts>
            <Fact label="Email" value={email} long />
            <Fact label="Machines" value="2 of 4" />
          </Facts>
        </section>
      </Root>,
    );
    expect(isCut(email)).toBe(false);
    expect(box(email).height).toBeGreaterThan(box("2 of 4").height);
  });

  describe("on a phone", () => {
    it.each([320, 390])("should cut no value at %i px", async (width) => {
      await renderFacts(width);
      for (const value of [NAME, EMAIL, KEY]) expect(isCut(value)).toBe(false);
    });
  });

  it.each([390, 768, 1000, 1440])(
    "should show a long value in full on one line at %i px",
    async (width) => {
      await renderFacts(width);
      for (const value of [EMAIL, KEY]) {
        expect(isCut(value)).toBe(false);
        expect(box(value).height).toBe(box("2 of 4").height);
      }
      expect(box(KEY).right).toBeLessThan(copyButton().getBoundingClientRect().left);
    },
  );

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

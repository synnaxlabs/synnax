// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax as Client } from "@synnaxlabs/client";
import { createTestClient, newVirtualChannel } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Channel } from "@/platform/channel";
import { Modals } from "@/platform/modals";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

type Open = ReturnType<typeof Channel.useEditModal>;

const openEditor = async (
  c: Client,
  ch: channel.Channel,
  initialValue = "",
): Promise<HTMLTextAreaElement> => {
  const { wrapper } = await createConsoleWrapper({ client: c });
  let open: Open | undefined;
  const Opener = () => {
    open = Channel.useEditModal();
    return null;
  };
  await act(async () => {
    render(
      <Modals.Stack>
        <Opener />
      </Modals.Stack>,
      { wrapper },
    );
  });
  act(() => {
    open!({ payload: { ...ch.payload, description: initialValue } });
  });
  const textarea = await screen.findByLabelText<HTMLTextAreaElement>("Description");
  // The dialog opens on the name.
  const name = screen.getByRole("textbox", { name: "Channel name" });
  await waitFor(() => expect(document.activeElement).toBe(name));
  act(() => textarea.focus());
  return textarea;
};

const isOpen = (): boolean => screen.queryByLabelText("Description") != null;

// The text of el needs no more width than its content box has, to 0.01 px: a box that
// loses a fraction of a pixel shows an ellipsis in an engine with no scroll timeline.
const whole = (el: Element): boolean => {
  const range = document.createRange();
  range.selectNodeContents(el);
  const style = getComputedStyle(el);
  const inset = ["paddingLeft", "paddingRight", "borderLeftWidth", "borderRightWidth"]
    .map((k) =>
      parseFloat(style.getPropertyValue(k.replace(/[A-Z]/g, "-$&").toLowerCase())),
    )
    .reduce((a, b) => a + b, 0);
  return (
    range.getBoundingClientRect().width <=
    el.getBoundingClientRect().width - inset + 0.01
  );
};

// The rule that Lyra applies where an engine has no scroll timeline (Safari < 26).
const NO_SCROLL_TIMELINE = `.lyra-text.lyra-text--overflow-fade {
  display: block;
  text-overflow: ellipsis;
  animation: none;
}`;

const emulateNoScrollTimeline = (): (() => void) => {
  const style = document.createElement("style");
  style.textContent = NO_SCROLL_TIMELINE;
  document.head.append(style);
  return () => style.remove();
};

const within = (inner: DOMRect, outer: DOMRect): boolean =>
  inner.left >= outer.left - 1 && inner.right <= outer.right + 1;

describe("Check: the channel description editor", () => {
  afterEach(async () => {
    await page.viewport(1280, 800);
  });

  it("should add a line on Enter and stay open", async () => {
    const ch = await newVirtualChannel(client);
    const textarea = await openEditor(client, ch);
    await userEvent.keyboard("one{Enter}two");
    expect(textarea.value).toEqual("one\ntwo");
    expect(isOpen()).toBe(true);
    expect((await client.channels.retrieve(ch.key)).description).toEqual("");
  });

  it("should save the trimmed text on Mod+Enter and close", async () => {
    const ch = await newVirtualChannel(client);
    await openEditor(client, ch);
    await userEvent.keyboard("one{Enter}two  {Control>}{Enter}{/Control}");
    await waitFor(() => expect(isOpen()).toBe(false));
    await expect
      .poll(async () => (await client.channels.retrieve(ch.key)).description)
      .toEqual("one\ntwo");
  });

  it("should close on Escape and save nothing", async () => {
    const ch = await newVirtualChannel(client);
    await openEditor(client, ch, "kept");
    await userEvent.keyboard(" more{Escape}");
    await waitFor(() => expect(isOpen()).toBe(false));
    expect((await client.channels.retrieve(ch.key)).description).toEqual("");
  });

  it("should save text at the cap with white space around it and close", async () => {
    const ch = await newVirtualChannel(client);
    const textarea = await openEditor(client, ch);
    await userEvent.fill(textarea, ` ${"a".repeat(1024)}\n`);
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    await waitFor(() => expect(isOpen()).toBe(false));
    await expect
      .poll(async () => (await client.channels.retrieve(ch.key)).description)
      .toEqual("a".repeat(1024));
  });

  it("should show the cap for text past it once trimmed and save nothing", async () => {
    const ch = await newVirtualChannel(client);
    const textarea = await openEditor(client, ch);
    await userEvent.fill(textarea, ` ${"a".repeat(1025)}\n`);
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    await screen.findByText("Description must be at most 1024 characters long");
    expect(isOpen()).toBe(true);
    expect((await client.channels.retrieve(ch.key)).description).toEqual("");
  });

  it.each([
    [360, false],
    [420, false],
    [513, false],
    [640, false],
    [360, true],
    [420, true],
    [513, true],
    [640, true],
  ])(
    "should keep the whole action and the close button %i px wide, emulated %s",
    async (width, emulated) => {
      await page.viewport(width, 700);
      if (emulated) onTestFinished(emulateNoScrollTimeline());
      const ch = await client.channels.create({
        name: `pressure_${"transducer_".repeat(12)}${id.create()}`,
        dataType: "float32",
        virtual: true,
      });
      await openEditor(client, ch);
      const header = document.querySelector(".lyra-modal__header");
      const segments = header?.querySelectorAll(".lyra-breadcrumb__segment");
      const close = screen.getByLabelText("Close");
      expect(header).not.toBeNull();
      expect(segments?.length).toEqual(2);
      const last = segments![1];
      expect(last.textContent).toEqual("Edit");
      expect(whole(last)).toBe(true);
      const headerBox = header!.getBoundingClientRect();
      expect(within(close.getBoundingClientRect(), headerBox)).toBe(true);
      expect(close.getBoundingClientRect().right).toBeLessThanOrEqual(width);
      expect(last.getBoundingClientRect().right).toBeLessThanOrEqual(
        close.getBoundingClientRect().left,
      );
    },
  );
});

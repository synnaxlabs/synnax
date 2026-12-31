// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { type Locator, page, userEvent } from "vitest/browser";

import { Button } from "@/button";
import { Dialog } from "@/dialog";
import { Shortcut } from "@/shortcut";
import { renderThemed } from "@/styletest";

// Longer than the time the dialog stays open after the pointer leaves.
const PAST_CLOSE_DELAY = 400;

const wait = async (ms: number): Promise<void> =>
  await new Promise((resolve) => setTimeout(resolve, ms));

// WebKit does not focus a button on a click.
const focus = (locator: Locator): void => {
  const el = locator.element();
  if (!(el instanceof HTMLElement)) throw new Error("expected an element");
  el.focus();
};

const Trigger = (props: Button.ButtonProps): ReactElement => (
  <Button.Button ref={Dialog.useContext().triggerRef} {...props}>
    Problems
  </Button.Button>
);

const HoverDialog = (): ReactElement => {
  const { close, frame, trigger, dialog } = Dialog.useHoverOpen();
  return (
    <Dialog.Frame {...frame}>
      <Trigger {...trigger} />
      <Dialog.Dialog {...dialog}>
        <Button.Button onClick={close}>Open the task</Button.Button>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};

const setup = async () => {
  await renderThemed(
    <Shortcut.Provider>
      <HoverDialog />
      <button style={{ position: "fixed", bottom: 0, right: 0 }}>Elsewhere</button>
    </Shortcut.Provider>,
  );
  const elsewhere = page.getByRole("button", { name: "Elsewhere" });
  // The pointer can rest where the trigger mounts, from the spec before this one.
  await userEvent.hover(elsewhere);
  await wait(PAST_CLOSE_DELAY);
  return {
    elsewhere,
    trigger: page.getByRole("button", { name: "Problems" }),
    item: page.getByRole("button", { name: "Open the task" }),
    dialog: page.getByRole("dialog"),
  };
};

describe("Dialog.useHoverOpen", () => {
  it("should open while the pointer is on the trigger, and close after", async () => {
    const { trigger, dialog, elsewhere } = await setup();
    await expect.element(dialog).not.toBeInTheDocument();
    await userEvent.hover(trigger);
    await expect.element(dialog).toBeVisible();
    await userEvent.hover(elsewhere);
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("should stay open while the pointer is on the dialog", async () => {
    const { trigger, item, dialog, elsewhere } = await setup();
    await userEvent.hover(trigger);
    await expect.element(dialog).toBeVisible();
    await userEvent.hover(item);
    await wait(PAST_CLOSE_DELAY);
    await expect.element(dialog).toBeVisible();
    await userEvent.hover(elsewhere);
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("should leave the focus where it is when the pointer opens it", async () => {
    const { trigger, dialog, elsewhere } = await setup();
    focus(elsewhere);
    await userEvent.hover(trigger);
    await expect.element(dialog).toBeVisible();
    await expect.element(elsewhere).toHaveFocus();
  });

  it("should stay open after a click until a click elsewhere", async () => {
    const { trigger, dialog, elsewhere } = await setup();
    await userEvent.click(trigger);
    await userEvent.hover(elsewhere);
    await wait(PAST_CLOSE_DELAY);
    await expect.element(dialog).toBeVisible();
    await userEvent.click(elsewhere);
    await expect.element(dialog).not.toBeInTheDocument();
  });

  it("should close on Escape and give the focus back to the trigger", async () => {
    const { trigger, item, dialog } = await setup();
    await userEvent.click(trigger);
    await expect.element(dialog).toBeVisible();
    focus(item);
    await userEvent.keyboard("{Escape}");
    await expect.element(dialog).not.toBeInTheDocument();
    await expect.element(trigger).toHaveFocus();
  });

  it("should open from the keyboard", async () => {
    const { trigger, dialog } = await setup();
    focus(trigger);
    await userEvent.keyboard("{Enter}");
    await expect.element(dialog).toBeVisible();
    await expect.element(trigger).toHaveFocus();
  });

  it("should close when the caller closes it", async () => {
    const { trigger, item, dialog } = await setup();
    await userEvent.click(trigger);
    await userEvent.click(item);
    await expect.element(dialog).not.toBeInTheDocument();
  });
});

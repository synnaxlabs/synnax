// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it } from "vitest";

import { Modals } from "@/platform/modals";
import {
  findButton,
  findDismissButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";

type ConfirmParams = Parameters<ReturnType<typeof Modals.useConfirm>>[0];

const BASE: ConfirmParams = {
  message: "Are you sure?",
  description: "This cannot be undone.",
};

const openConfirm = async (
  params: ConfirmParams,
): Promise<ModalOpenerHandle<Promise<boolean | null>>> =>
  await renderModalOpener(Modals.useConfirm, [params]);

describe("Confirm", () => {
  it("should display the prompt and resolve true when confirmed", async () => {
    const handle = await openConfirm({ ...BASE, title: "Delete Channel" });
    await waitFor(() => expect(screen.getByText("Delete Channel")).toBeTruthy());
    expect(screen.getByText("Are you sure?")).toBeTruthy();
    expect(screen.getByText("This cannot be undone.")).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: "Confirm" }));
    await expect(handle.result()).resolves.toBe(true);
    await waitFor(() => expect(screen.queryByText("Are you sure?")).toBeNull());
  });

  it("should name the dialog by its message", async () => {
    await openConfirm(BASE);
    expect(await screen.findByRole("dialog", { name: "Are you sure?" })).toBeTruthy();
  });

  it("should resolve false and close the modal when cancelled", async () => {
    const handle = await openConfirm(BASE);
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await expect(handle.result()).resolves.toBe(false);
    await waitFor(() => expect(screen.queryByText("Are you sure?")).toBeNull());
  });

  it("should resolve true when confirmed with Mod+Enter", async () => {
    const handle = await openConfirm(BASE);
    await screen.findByRole("button", { name: "Confirm" });
    fireEvent.keyDown(document.body, { key: "Enter", code: "Enter", ctrlKey: true });
    await expect(handle.result()).resolves.toBe(true);
  });

  it("should resolve null when dismissed without an answer", async () => {
    const handle = await openConfirm(BASE);
    await screen.findByText("Are you sure?");
    fireEvent.click(findDismissButton());
    await expect(handle.result()).resolves.toBeNull();
  });

  it("should honor custom confirm and cancel labels", async () => {
    const handle = await openConfirm({
      ...BASE,
      confirm: { label: "Yes" },
      cancel: { label: "No" },
    });
    expect(await screen.findByRole("button", { name: "No" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Yes" }));
    await expect(handle.result()).resolves.toBe(true);
  });

  it("should answer each invocation independently when reopened", async () => {
    const handle = await openConfirm(BASE);
    fireEvent.click(await screen.findByRole("button", { name: "Confirm" }));
    await expect(handle.result()).resolves.toBe(true);
    await waitFor(() => expect(screen.queryByText("Are you sure?")).toBeNull());
    handle.reopen();
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await expect(handle.result()).resolves.toBe(false);
  });

  it("should advertise escape on the cancel button", async () => {
    await openConfirm(BASE);
    const cancel = findButton("Cancel");
    const hint = cancel.querySelector('[aria-label="shortcut"]');
    // Escape dismisses the modal, and Cancel is the button that action belongs to.
    // The confirm side already advertises Ctrl+Enter, so the pair reads together.
    expect(hint?.textContent?.toLowerCase()).toContain("esc");
  });
});

const Either: Modals.Content<ConfirmParams, string> = ({ close, ...rest }) =>
  createElement(Modals.ConfirmLayout, {
    ...rest,
    alternative: { label: "Later", onClick: () => close("later") },
    onConfirm: () => close("now"),
    onCancel: () => close(),
  });

const useEither = Modals.createPrompt<string, ConfirmParams>(Either);

describe("ConfirmLayout", () => {
  it("should offer a second way to go on, between Cancel and Confirm", async () => {
    const handle = await renderModalOpener(useEither, [BASE]);
    await screen.findByRole("button", { name: "Later" });
    const names = screen
      .getAllByRole("button")
      .map(({ textContent }) => textContent ?? "")
      .filter((name) => /Cancel|Later|Confirm/.test(name));
    expect(names).toHaveLength(3);
    expect(names[0]).toContain("Cancel");
    expect(names[1]).toContain("Later");
    expect(names[2]).toContain("Confirm");
    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    await expect(handle.result()).resolves.toBe("later");
  });

  it("should keep the submit key for Confirm", async () => {
    const handle = await renderModalOpener(useEither, [BASE]);
    await screen.findByRole("button", { name: "Later" });
    fireEvent.keyDown(document.body, { key: "Enter", code: "Enter", ctrlKey: true });
    await expect(handle.result()).resolves.toBe("now");
  });

  it("should show no second way to go on by default", async () => {
    await openConfirm(BASE);
    await screen.findByRole("button", { name: "Confirm" });
    expect(screen.queryByRole("button", { name: "Later" })).toBeNull();
  });
});

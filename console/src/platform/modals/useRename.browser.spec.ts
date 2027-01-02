// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page } from "vitest/browser";

import { Modals } from "@/platform/modals";
import {
  findDismissButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { getBySelector } from "@/testutil";

const openRename = async (
  params: Modals.RenameParams = {},
): Promise<ModalOpenerHandle<Promise<string | null>>> =>
  await renderModalOpener(Modals.useRename, [params]);

const getInput = (): HTMLInputElement => screen.getByRole("textbox");

describe("Rename", () => {
  it("should populate the input with the initial value", async () => {
    await openRename({ initialValue: "original" });
    await waitFor(() => expect(getInput().value).toEqual("original"));
  });

  it("should wrap a long description at the width of a confirm", async () => {
    const { innerWidth, innerHeight } = window;
    await page.viewport(1280, 800);
    onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
    await openRename({ description: "Scripts use this handle. ".repeat(20) });
    await screen.findByRole("textbox");
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize);
    const prompt = getBySelector(document.body, ".console-rename");
    expect(prompt.getBoundingClientRect().width).toBeCloseTo(110 * rem, 0);
  });

  it("should resolve with the edited value and close the modal when saved", async () => {
    const handle = await openRename({ initialValue: "original" });
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "renamed" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toEqual("renamed");
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
  });

  it.each(["  renamed ", "\trenamed", "renamed\u00A0"])(
    "should resolve with %j without the spaces at its ends",
    async (value) => {
      const handle = await openRename({ initialValue: "original" });
      fireEvent.change(await screen.findByRole("textbox"), { target: { value } });
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await expect(handle.result()).resolves.toEqual("renamed");
    },
  );

  it.each([
    ["an empty name", ""],
    ["a name of only spaces", "   "],
    ["a name of only a next line character", "\u0085"],
  ])("should refuse to save %s until a name is entered", async (_, initialValue) => {
    const handle = await openRename({ allowEmpty: false, initialValue });
    const save = await screen.findByRole("button", { name: "Save" });
    expect(save.className).toContain("lyra--disabled");
    const settled = vi.fn();
    void handle.result()?.then(settled, settled);
    fireEvent.click(save);
    await act(async () => {});
    expect(settled).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox")).toBeTruthy();
    fireEvent.change(getInput(), { target: { value: "channel_1" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toEqual("channel_1");
  });

  it("should show the description until an error takes its place", async () => {
    await openRename({
      initialValue: "bad",
      description: "The plot shows it",
      validate: () => "Name is taken",
    });
    await screen.findByText("The plot shows it");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Name is taken");
    expect(screen.queryByText("The plot shows it")).toBeNull();
  });

  it("should close only after the save ends", async () => {
    let finish = () => {};
    const save = vi.fn(
      async () =>
        await new Promise<boolean>((resolve) => (finish = () => resolve(true))),
    );
    const handle = await openRename({ initialValue: "tank", save });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith("tank"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(save).toHaveBeenCalledOnce();
    fireEvent.click(findDismissButton());
    expect(screen.getByRole("textbox")).toBeTruthy();
    finish();
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    await expect(handle.result()).resolves.toEqual("tank");
  });

  it("should show why a save failed and stay open until one succeeds", async () => {
    const save = vi
      .fn<(name: string) => Promise<boolean>>()
      .mockRejectedValueOnce(new Error("Name is taken"))
      .mockResolvedValueOnce(true);
    const handle = await openRename({ initialValue: "tank", save });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Name is taken");
    fireEvent.change(getInput(), { target: { value: "tank_2" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    await expect(handle.result()).resolves.toEqual("tank_2");
  });

  it("should stay open with no error when a save resolves false", async () => {
    const save = vi
      .fn<(name: string) => Promise<boolean>>()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true);
    const handle = await openRename({ initialValue: "tank", save });
    // The refusal sets state, so the click waits for the save to settle.
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
    });
    expect(save).toHaveBeenCalledOnce();
    expect(getInput().value).toEqual("tank");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
    });
    await expect(handle.result()).resolves.toEqual("tank");
  });

  it("should show why a name is invalid and stay open until it is valid", async () => {
    const validate = (name: string) =>
      name.includes(" ") ? "Name cannot have spaces" : undefined;
    const handle = await openRename({ initialValue: "bad name", validate });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Name cannot have spaces");
    expect(getInput().value).toEqual("bad name");
    fireEvent.change(getInput(), { target: { value: "good_name" } });
    await waitFor(() =>
      expect(screen.queryByText("Name cannot have spaces")).toBeNull(),
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toEqual("good_name");
  });

  it("should validate the text that it saves", async () => {
    const validate = vi.fn((name: string) =>
      name.includes(" ") ? "Identifier cannot have spaces" : undefined,
    );
    const handle = await openRename({ initialValue: " dev_1 ", validate });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toEqual("dev_1");
    expect(validate).toHaveBeenCalledWith("dev_1");
  });

  it("should resolve null when empty values are allowed and saved empty", async () => {
    const handle = await openRename({ allowEmpty: true });
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toBeNull();
  });

  it("should resolve null when dismissed without saving", async () => {
    const handle = await openRename({ initialValue: "original" });
    await screen.findByRole("textbox");
    fireEvent.click(findDismissButton());
    await expect(handle.result()).resolves.toBeNull();
  });

  it("should close with no name and run the alternative on a click of it", async () => {
    const onClick = vi.fn();
    const handle = await openRename({ alternative: { label: "Import", onClick } });
    fireEvent.click(await screen.findByRole("button", { name: "Import" }));
    await expect(handle.result()).resolves.toBeNull();
    expect(onClick).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
  });

  it("should commit the name with a custom action", async () => {
    const handle = await openRename({ action: "Add" });
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "x" } });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));
    await expect(handle.result()).resolves.toEqual("x");
  });

  it("should render a custom title and label", async () => {
    await openRename({ title: "Rename Range", label: "Range name" });
    await waitFor(() => expect(screen.getByText("Rename Range")).toBeTruthy());
    expect(screen.getByText("Range name")).toBeTruthy();
  });
});

const useAskRangeName = (): ((name: string) => Promise<string | null>) =>
  Modals.useAskName("Range");

describe("useAskName", () => {
  it.each([
    ["the new name", "renamed", "renamed"],
    ["null when the name stays the same", "original", null],
  ])("should resolve with %s", async (_, value, expected) => {
    const handle = await renderModalOpener(useAskRangeName, ["original"]);
    const input = await screen.findByRole("textbox");
    expect(input).toHaveValue("original");
    fireEvent.change(input, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await expect(handle.result()).resolves.toEqual(expected);
  });
});

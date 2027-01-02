// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, ValidationError } from "@synnaxlabs/client";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Modals } from "@/platform/modals";
import {
  findDismissButton,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";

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
    await waitFor(() =>
      expect(save).toHaveBeenCalledExactlyOnceWith("tank", expect.anything()),
    );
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
      .fn<NonNullable<Modals.RenameParams["save"]>>()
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

  describe("save", () => {
    const refuse = (field: string, message: string): PathError =>
      new PathError([field], new ValidationError(message));

    it("should show a name that the Core refuses and stay open until one saves", async () => {
      const save = vi.fn<NonNullable<Modals.RenameParams["save"]>>(
        async (name, { showError }) => {
          if (name === "free") return true;
          expect(showError?.(refuse("name", "is taken"))).toBe(true);
          return false;
        },
      );
      const handle = await openRename({ initialValue: "taken", save });
      fireEvent.click(await screen.findByRole("button", { name: "Save" }));
      await screen.findByText("Name is taken");
      expect(getInput().value).toEqual("taken");
      fireEvent.change(getInput(), { target: { value: "free" } });
      expect(screen.queryByText("Name is taken")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
      await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
      await expect(handle.result()).resolves.toEqual("free");
    });

    it("should leave a refusal of another field to the caller", async () => {
      const shown = vi.fn();
      await openRename({
        initialValue: "plot",
        save: async (_, { showError }) => {
          shown(showError?.(refuse("parent", "is gone")));
          return false;
        },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Save" }));
      await waitFor(() => expect(shown).toHaveBeenCalledExactlyOnceWith(false));
      expect(screen.queryByText("Parent is gone")).toBeNull();
      expect(getInput().value).toEqual("plot");
    });

    it("should leave the refusal of a name that the user changed since to the caller", async () => {
      const { promise, resolve } = Promise.withResolvers<void>();
      const shown = vi.fn();
      await openRename({
        initialValue: "taken",
        save: async (_, { showError }) => {
          await promise;
          shown(showError?.(refuse("name", "is taken")));
          return false;
        },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Save" }));
      fireEvent.change(getInput(), { target: { value: "other" } });
      await act(async () => resolve());
      expect(shown).toHaveBeenCalledExactlyOnceWith(false);
      expect(screen.queryByText("Name is taken")).toBeNull();
    });

    it("should stay open on a dismiss while it saves", async () => {
      const { promise, resolve } = Promise.withResolvers<boolean>();
      const handle = await openRename({ initialValue: "x", save: () => promise });
      fireEvent.click(await screen.findByRole("button", { name: "Save" }));
      fireEvent.click(findDismissButton());
      expect(getInput()).toBeTruthy();
      await act(async () => resolve(true));
      await expect(handle.result()).resolves.toEqual("x");
    });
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

describe("useEditName", () => {
  type Edit = ReturnType<typeof Modals.useEditName>;

  const open = async (
    save: Modals.SaveName,
  ): Promise<ModalOpenerHandle<Promise<void>>> =>
    await renderModalOpener(
      (): Edit => Modals.useEditName("Range"),
      ["original", save],
    );

  const commit = async (value: string): Promise<void> => {
    const input = await screen.findByRole("textbox");
    expect(input).toHaveValue("original");
    fireEvent.change(input, { target: { value } });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save" }));
    });
  };

  it("should save the new name and close the dialog", async () => {
    const save = vi.fn<Modals.SaveName>().mockResolvedValue(true);
    const handle = await open(save);
    await commit("renamed");
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    await handle.result();
    expect(save).toHaveBeenCalledExactlyOnceWith("renamed", expect.anything());
  });

  it("should close without a save when the name stays the same", async () => {
    const save = vi.fn<Modals.SaveName>().mockResolvedValue(true);
    const handle = await open(save);
    await commit("original");
    await waitFor(() => expect(screen.queryByRole("textbox")).toBeNull());
    await handle.result();
    expect(save).not.toHaveBeenCalled();
  });

  it("should stay open and show a name that the Core refuses", async () => {
    await open(async (_, opts) => {
      opts?.showError?.(new PathError("name", new ValidationError("is taken")));
      return false;
    });
    await commit("taken");
    await screen.findByText("Name is taken");
    expect(getInput().value).toEqual("taken");
  });

  it("should save through the edit of the surface and open no dialog", async () => {
    const save = vi.fn<Modals.SaveName>().mockResolvedValue(true);
    const handle = await renderModalOpener(
      (): Edit =>
        Modals.useEditName("Range", async (save) => {
          await save("in place");
        }),
      ["original", save],
    );
    await handle.result();
    expect(save).toHaveBeenCalledExactlyOnceWith("in place");
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});

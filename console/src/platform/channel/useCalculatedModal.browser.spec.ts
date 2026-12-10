// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Channel } from "@/platform/channel";
import {
  findButton,
  findLastButton,
  getSwitch,
  type ModalOpenerHandle,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { MONACO_TIMEOUT } from "@/testutil";

const client = createTestClient();

const openModal = async (
  params?: Channel.CalculatedModalParams,
  analytics?: Analytics.Sink,
): Promise<ModalOpenerHandle<void>> => {
  const handle = await renderModalOpener(Channel.useCalculatedModal, [params ?? {}], {
    client,
    analytics,
  });
  await screen.findByPlaceholderText("Channel name");
  // The expression editor suspends until Monaco loads. A suspension during the
  // synchronous act of a later fireEvent fails the test.
  await waitFor(() => expect(document.querySelector(".pluto-editor")).not.toBeNull(), {
    timeout: MONACO_TIMEOUT,
  });
  return handle;
};

describe("useCalculatedModal", { timeout: MONACO_TIMEOUT }, () => {
  describe("operation selection", () => {
    it("should hide the window and reset-channel fields for the none operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Derivative")).toBeTruthy());
      expect(screen.queryByText("Window")).toBeNull();
      expect(screen.queryByText("Reset channel")).toBeNull();
    });

    it("should hide the window and reset-channel fields for the derivative operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Window")).toBeTruthy());
      fireEvent.click(screen.getByText("Derivative"));
      await waitFor(() => expect(screen.queryByText("Window")).toBeNull());
      expect(screen.queryByText("Reset channel")).toBeNull();
    });

    it("should show the window and reset-channel fields when switching to a windowed operation", async () => {
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Window")).toBeTruthy());
      expect(screen.getByText("Reset channel")).toBeTruthy();
    });
  });

  describe("reset channel picker", () => {
    it("should list boolean channels and exclude other data types", async () => {
      const base = uniqueName("reset");
      await client.channels.create({
        name: `${base}_bool`,
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      await client.channels.create({
        name: `${base}_u8`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      await openModal();
      await waitFor(() => expect(screen.getByText("Average")).toBeTruthy());
      fireEvent.click(screen.getByText("Average"));
      await waitFor(() => expect(screen.getByText("Reset channel")).toBeTruthy());
      fireEvent.click(screen.getByText("Select channel"));
      fireEvent.change(await screen.findByPlaceholderText("Search channels..."), {
        target: { value: base },
      });
      await screen.findByText(`${base}_bool`);
      expect(screen.queryByText(`${base}_u8`)).toBeNull();
    });
  });

  describe("validation", () => {
    it("should keep the modal open and show errors when the name and expression are empty", async () => {
      await openModal();
      await expect
        .poll(() => findButton("Create").className.includes("disabled"))
        .toBe(false);
      fireEvent.click(findButton("Create"));
      await expect.poll(() => screen.queryByText("Name is required")).toBeTruthy();
      expect(
        screen.getByText("Expression must contain a return statement"),
      ).toBeTruthy();
      expect(screen.getByPlaceholderText("Channel name")).toBeTruthy();
    });
  });

  describe("create more", () => {
    it("should keep the modal open and reset the form when create more is enabled", async () => {
      await openModal();
      const name = uniqueName("calc_more");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("return 1");
      fireEvent.click(getSwitch("Create more"));
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.expression).toBe("return 1");
      });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(""),
      );
      expect(document.querySelector(".pluto-editor .view-lines")?.textContent).toBe("");
    });

    it("should focus the name field after a create from the editor", async () => {
      await openModal();
      const name = uniqueName("calc_focus");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: name },
      });
      fireEvent.click(getSwitch("Create more"));
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("return 1");
      await act(async () => {
        fireEvent.click(findButton("Create"));
      });
      await waitFor(async () => {
        const created = await client.channels.retrieve(name);
        expect(created.expression).toBe("return 1");
      });
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByPlaceholderText("Channel name"),
        ),
      );
    });

    it("should not offer create more when editing a channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(ch.name),
      );
      expect(screen.queryByText("Create more")).toBeNull();
    });
  });

  describe("edit mode", () => {
    it("should prefill the form from the existing channel and persist edits on save", async () => {
      const name = uniqueName("calc");
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(name),
      );
      const next = uniqueName("calc_renamed");
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: next },
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(async () => {
        const updated = await client.channels.retrieve(ch.key);
        expect(updated.name).toBe(next);
        expect(updated.expression).toBe("return 2");
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
    });

    it("should plan a rename first, and save the other edits only on Rename", async () => {
      const name = uniqueName("calc");
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      const programOf = (channel: string): string =>
        `func a() f64 {\n    return ${channel}\n}`;
      const program = await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: { mode: "text", text: { raw: programOf(name) } },
      });
      const textOf = async (): Promise<string> => {
        const { source } = await client.arcs.retrieve(program.key);
        if (source.mode !== "text")
          throw new Error("expected a program written as text");
        return source.text.raw;
      };
      await openModal({ channelKey: ch.key });
      const input = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
      await waitFor(() => expect(input.value).toBe(name));
      const next = uniqueName("calc_renamed");
      fireEvent.change(input, { target: { value: next } });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("{End} + 1");
      const title = `Rename channel ${name} to ${next}`;
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await screen.findByText(title);
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText(title)).toBeNull());
      expect(input.value).toBe(next);
      const kept = await client.channels.retrieve(ch.key);
      expect(kept.name).toBe(name);
      expect(kept.expression).toBe("return 2");
      expect(await textOf()).toBe(programOf(name));
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await screen.findByText(title);
      await waitFor(() =>
        expect(findLastButton("Rename").getAttribute("aria-disabled")).toBeNull(),
      );
      fireEvent.click(findLastButton("Rename"));
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      const saved = await client.channels.retrieve(ch.key);
      expect(saved.name).toBe(next);
      expect(saved.expression).toBe("return 2 + 1");
      expect(await textOf()).toBe(programOf(next));
    });

    it("should save the other edits with a rename that changes nothing else", async () => {
      const name = uniqueName("calc");
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      await openModal({ channelKey: ch.key });
      const input = screen.getByPlaceholderText<HTMLInputElement>("Channel name");
      await waitFor(() => expect(input.value).toBe(name));
      const next = uniqueName("calc_renamed");
      fireEvent.change(input, { target: { value: next } });
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      await userEvent.click(editor);
      await userEvent.keyboard("{End} + 1");
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      expect(screen.queryByRole("dialog")).toBeNull();
      const saved = await client.channels.retrieve(ch.key);
      expect(saved.name).toBe(next);
      expect(saved.expression).toBe("return 2 + 1");
    });

    it("should not report an edited channel as created", async () => {
      const ch = await client.channels.create({
        name: uniqueName("calc"),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: "return 2",
      });
      const analytics = createTestSink();
      await openModal({ channelKey: ch.key }, analytics);
      await waitFor(() =>
        expect(
          screen.getByPlaceholderText<HTMLInputElement>("Channel name").value,
        ).toBe(ch.name),
      );
      fireEvent.change(screen.getByPlaceholderText("Channel name"), {
        target: { value: uniqueName("calc_renamed") },
      });
      await act(async () => {
        fireEvent.click(findButton("Save"));
      });
      await waitFor(() =>
        expect(screen.queryByPlaceholderText("Channel name")).toBeNull(),
      );
      expect(analytics.capture).not.toHaveBeenCalled();
    });
  });
});

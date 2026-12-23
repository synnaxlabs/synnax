// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep, id } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ComponentProps, FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { Readout } from "@/schematic/node/general/readout";
import { CreatePromptStub } from "@/schematic/node/testutil";
import { createAsyncSynnaxWrapper, pickOption, renderForm } from "@/testutil";

type Config = Omit<z.input<typeof schematic.readoutNodeConfigZ>, "variant">;

type Tab = ComponentProps<typeof Readout.spec.Form>["tab"];

const path = deep.path<schematic.ReadoutNodeConfig>();

const client = createTestClient();

describe("Readout form", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Base = await createAsyncSynnaxWrapper({ client });
    wrapper = ({ children }) => (
      <Base>
        <CreatePromptStub>{children}</CreatePromptStub>
      </Base>
    );
  });

  const createChannel = async (dataType: DataType) =>
    await client.channels.create({
      name: `readout_${id.create()}`,
      dataType,
      virtual: true,
    });

  const createEnumeration = async () =>
    await client.enumerations.create({
      name: `readout-${id.create()}`,
      entries: [{ key: id.create(), name: "Open", value: 1 }],
    });

  const render = (config: Config = {}, tab: Tab = "telemetry") =>
    renderForm(
      <Readout.spec.Form tab={tab} onTabChange={vi.fn()} />,
      schematic.readoutNodeConfigZ.parse({ variant: "readout", ...config }),
      schematic.readoutNodeConfigZ,
      wrapper,
    );

  const NUMBER_FIELDS = ["Averaging window", "Units", "Notation", "Precision"];

  const tabs = (): string[] =>
    screen.getAllByRole("tab").map((tab) => tab.textContent ?? "");

  const fields = (): string[] =>
    NUMBER_FIELDS.filter((field) => screen.queryByText(field) != null);

  it("should store 0 when the channel is cleared", async () => {
    const ch = await createChannel(DataType.STRING);
    const { findByLabelText, value } = render({ channel: ch.key });
    fireEvent.click(await findByLabelText(`Clear ${ch.name}`));
    await waitFor(() => expect(value(path.channel)).toBe(0));
  });

  describe("width", () => {
    const input = async (): Promise<HTMLInputElement> => {
      const label = await screen.findByText("Width");
      const el = label.closest(".lyra-input__item")?.querySelector("input");
      if (el == null) throw new Error("expected a width input");
      return el;
    };
    const type = async (text: string): Promise<void> => {
      const el = await input();
      fireEvent.change(el, { target: { value: text } });
      fireEvent.blur(el);
    };

    it("should be automatic until a person types one", async () => {
      const { value } = render({}, "style");
      expect((await input()).value).toBe("");
      expect(screen.getByText("Auto")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Auto" })).toBeNull();
      await type("120");
      expect(value(path.inlineSize)).toBe(120);
      expect(screen.queryByText("Auto")).toBeNull();
    });

    it("should have a drag handle only when it has a width to start from", async () => {
      render({}, "style");
      const handle = async (): Promise<Element | null> =>
        (await input())
          .closest(".lyra-input__item")
          ?.querySelector(".lyra-input__drag-btn") ?? null;
      expect(await handle()).toBeNull();
      await type("120");
      expect(await handle()).not.toBeNull();
    });

    it("should go back to automatic with its button", async () => {
      const { value } = render({ inlineSize: 120 }, "style");
      expect((await input()).value).toBe("120");
      fireEvent.click(screen.getByRole("button", { name: "Auto" }));
      expect(value(path.inlineSize)).toBeUndefined();
      expect((await input()).value).toBe("");
    });

    it("should go back to automatic when a person clears it", async () => {
      const { value } = render({ inlineSize: 120 }, "style");
      await type("");
      expect(value(path.inlineSize)).toBeUndefined();
    });
  });

  it("should store a picked enumeration", async () => {
    const created = await createEnumeration();
    const { findByRole, value } = render();
    fireEvent.click(await findByRole("button", { name: "Enumeration" }));
    await pickOption(created.name, "Search enumerations...");
    await waitFor(() => expect(value(path.enumeration)).toBe(created.key));
  });

  it("should offer a channel of each data type but video", async () => {
    const term = id.create();
    const channels = await client.channels.create(
      [
        DataType.STRING,
        DataType.JSON,
        DataType.BYTES,
        DataType.UINT8,
        DataType.FLOAT32,
      ].map((dataType, i) => ({ name: `${term}_${i}`, dataType, virtual: true })),
    );
    const video = await client.channels.create({
      name: `${term}_video`,
      dataType: DataType.VIDEO,
      virtual: true,
    });
    const { findByRole } = render();
    fireEvent.click(await findByRole("button", { name: /channel/i }));
    fireEvent.change(await screen.findByPlaceholderText(/search/i), {
      target: { value: term },
    });
    const list = await screen.findByRole("listbox");
    for (const ch of channels) await within(list).findByText(ch.name);
    expect(within(list).queryByText(video.name)).toBeNull();
  });

  it("should offer every field of a number", async () => {
    const ch = await createChannel(DataType.FLOAT32);
    const { findByText } = render({ channel: ch.key });
    await findByText(ch.name);
    expect(fields()).toEqual(NUMBER_FIELDS);
    expect(screen.queryByText("Enumeration")).not.toBeNull();
    expect(screen.queryByText("Timeout")).not.toBeNull();
    expect(tabs()).toEqual(["Telemetry", "Style", "Label", "Redline"]);
  });

  it.each([DataType.STRING, DataType.JSON, DataType.BYTES])(
    "should hide the fields of a number for a %s channel",
    async (dataType) => {
      const ch = await createChannel(dataType);
      render({ channel: ch.key });
      await waitFor(() => expect(fields()).toEqual([]));
      expect(screen.queryByText("Enumeration")).toBeNull();
      expect(screen.queryByText("Timeout")).not.toBeNull();
      expect(tabs()).toEqual(["Telemetry", "Style", "Label"]);
    },
  );

  it("should hide the fields of a number while it names one, and keep what they store", async () => {
    const ch = await createChannel(DataType.UINT8);
    const { key: enumeration } = await createEnumeration();
    const { value } = render({
      channel: ch.key,
      enumeration,
      units: "psi",
      precision: 4,
      rollingAverage: 8,
    });
    await waitFor(() => expect(fields()).toEqual([]));
    expect(tabs()).toEqual(["Telemetry", "Style", "Label"]);
    expect(value(path.units)).toBe("psi");
    expect(value(path.precision)).toBe(4);
    expect(value(path.rollingAverage)).toBe(8);
  });

  it("should show the enumeration of a text channel, so that it can be cleared", async () => {
    const ch = await createChannel(DataType.STRING);
    const { key: enumeration } = await createEnumeration();
    const { findByText } = render({ channel: ch.key, enumeration });
    await findByText(ch.name);
    expect(await findByText("Enumeration")).not.toBeNull();
  });

  it("should offer the same style for each kind", async () => {
    const { findByText } = render({}, "style");
    for (const label of ["Stroke", "Fill", "Text", "Size", "Width"])
      expect(await findByText(label)).not.toBeNull();
  });
});

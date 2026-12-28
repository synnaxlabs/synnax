// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Framer } from "@/platform/framer";
import {
  findButton,
  type ModalOpenerHandle,
  pressEscape,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { createTestClientWithGrants, resizePage } from "@/testutil";

const client = createTestClient();

type Params = Parameters<ReturnType<typeof Framer.useDeleteDataModal>>[0];

const open = async (
  params: Params,
  c: Synnax = client,
): Promise<ModalOpenerHandle<void>> => {
  // The browser opens at the size of a phone, where the timeline sits below the list.
  await resizePage(1440, 900);
  const handle = await renderModalOpener(Framer.useDeleteDataModal, [params], {
    client: c,
  });
  await screen.findByRole("checkbox", { name: "Select All channels" });
  return handle;
};

/**
 * @returns the second of the minute, in a minute that no other spec uses. A dialog
 * reads the ranges of every spec on the Core, so each spec needs its own time.
 */
const createClock = (): ((second: number) => TimeStamp) => {
  const start = TimeStamp.seconds(Math.floor(Math.random() * 1e7) * 60);
  return (second) => start.add(TimeSpan.seconds(second));
};

interface Written {
  ch: channel.Channel;
  /** @returns the time from one second to another. */
  between: (start: number, end: number) => TimeRange;
}

/** Creates a channel that holds 1 to 10, one sample each second. */
const createWritten = async (init: Partial<channel.New> = {}): Promise<Written> => {
  const ch = await client.channels.create({
    name: uniqueName("data"),
    dataType: DataType.FLOAT64,
    ...init,
  });
  const at = createClock();
  const seconds = Array.from({ length: 10 }, (_, i) => i + 1);
  await client.write(at(1), { time: seconds.map(at), [ch.key]: seconds });
  return { ch, between: (start, end) => new TimeRange(at(start), at(end)) };
};

const samplesOf = async ({ key }: channel.Channel): Promise<number[]> =>
  Array.from(await client.read(TimeRange.MAX, key)).map(Number);

const expectSamples = async (ch: channel.Channel, samples: number[]): Promise<void> =>
  await waitFor(async () => expect(await samplesOf(ch)).toEqual(samples));

/** Waits until the delete button shows the size and takes a click or its shortcut. */
const findSizedDelete = async (): Promise<HTMLElement> => {
  const button = await waitFor(() => {
    const found = findButton(/^Delete \d/);
    expect(found.getAttribute("aria-disabled")).toBeNull();
    return found;
  });
  // The shortcut registers in an effect, after the button shows.
  await act(async () => {});
  return button;
};

const choose = async (kind: string): Promise<void> => {
  fireEvent.click(await screen.findByText(kind));
};

const pressDelete = async (): Promise<void> => {
  const button = await findSizedDelete();
  await act(async () => {
    fireEvent.click(button);
  });
  await waitFor(() => expect(screen.queryByText("This cannot be undone.")).toBeNull());
};

describe("useDeleteDataModal", () => {
  it("should not let the user delete before a time is chosen", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    expect(await screen.findByText(/^1 channel with 160 B of saved data/)).toBeTruthy();
    expect(findButton("Delete").getAttribute("aria-disabled")).toEqual("true");
    await choose("All time");
    expect((await findSizedDelete()).textContent).toContain("Delete 160 B");
  });

  it("should delete all the data of the chosen channels alone", async () => {
    const [{ ch }, { ch: other }] = await Promise.all([
      createWritten(),
      createWritten(),
    ]);
    await open({ channels: [ch.key] });
    await choose("All time");
    await pressDelete();
    await expectSamples(ch, []);
    expect(await samplesOf(other)).toHaveLength(10);
  });

  it("should delete on the shortcut that the button shows", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    await choose("All time");
    await findSizedDelete();
    await act(async () => {
      pressSubmit();
    });
    await expectSamples(ch, []);
  });

  it("should delete nothing when the user leaves", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    await choose("All time");
    await findSizedDelete();
    await pressEscape();
    await waitFor(() =>
      expect(screen.queryByText("This cannot be undone.")).toBeNull(),
    );
    expect(await samplesOf(ch)).toHaveLength(10);
  });

  it("should name the ranges that lose data, and keep them on request", async () => {
    const { ch, between } = await createWritten();
    const range = await createTestRange(client, {
      timeRange: between(3, 5),
    });
    await open({ channels: [ch.key] });
    await choose("All time");
    await waitFor(() => expect(screen.getAllByText(range.name)).toHaveLength(2));
    fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
    await screen.findByText("Kept");
    await pressDelete();
    await expectSamples(ch, [3, 4]);
  });

  it("should start with the time of a range, in every channel", async () => {
    const { ch, between } = await createWritten();
    const range = await createTestRange(client, {
      timeRange: between(3, 5),
    });
    await open({ range: range.key });
    const all = screen.getByRole<HTMLInputElement>("checkbox", {
      name: "Select All channels",
    });
    expect(all.checked).toBe(true);
    // The specs share the Core, so this one leaves only its own channel chosen.
    fireEvent.click(all);
    fireEvent.change(screen.getByPlaceholderText("Search channels..."), {
      target: { value: ch.name },
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: "Select 1 match" }));
    await waitFor(() => expect(screen.getByText("1 selected")).toBeTruthy());
    expect((await findSizedDelete()).textContent).toContain("Delete 32 B");
    await pressDelete();
    await expectSamples(ch, [1, 2, 5, 6, 7, 8, 9, 10]);
  });

  it("should start with the channels in a folder, at any depth", async () => {
    const outer = await client.groups.create({
      name: uniqueName("outer"),
      scope: "channel",
    });
    const inner = await client.groups.create({
      name: uniqueName("inner"),
      parent: { type: "group", key: outer.key },
    });
    await Promise.all([
      createWritten({ group: outer.key }),
      createWritten({ group: inner.key }),
      createWritten(),
    ]);
    await open({ folders: [outer.key] });
    expect(await screen.findByText("2 selected")).toBeTruthy();
  });

  it("should say that the channels hold no data", async () => {
    const ch = await client.channels.create({
      name: uniqueName("empty"),
      dataType: DataType.FLOAT64,
    });
    await open({ channels: [ch.key] });
    expect(await screen.findByText("These channels have no saved data")).toBeTruthy();
    expect(findButton("Delete").getAttribute("aria-disabled")).toEqual("true");
  });

  it("should say why it cannot read the data, and read again on request", async () => {
    const { ch } = await createWritten();
    const reader = await createTestClientWithGrants(client, {
      retrieve: [channel.TYPE_RESOURCE_ID],
    });
    await open({ channels: [ch.key] }, reader);
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(findButton("Try again")).toBeTruthy();
  });

  describe("timeline", () => {
    const findSurface = async (): Promise<HTMLElement> => {
      await screen.findByText(/^Saved data per/);
      const surface = document.querySelector<HTMLElement>(
        ".console-delete-timeline__surface",
      );
      if (surface == null) throw new Error("timeline not found");
      return surface;
    };

    it("should choose the time that the user drags over", async () => {
      const { ch } = await createWritten();
      await open({ channels: [ch.key] });
      const surface = await findSurface();
      const { left, top, width, height } = surface.getBoundingClientRect();
      const at = (part: number) => ({
        clientX: left + width * part,
        clientY: top + height / 2,
        pointerId: 1,
        button: 0,
      });
      fireEvent.pointerDown(surface, at(0.5));
      fireEvent.pointerMove(surface, at(0.7));
      fireEvent.pointerMove(surface, at(0.99));
      fireEvent.pointerUp(surface, at(0.99));
      await pressDelete();
      await waitFor(async () => {
        const left = await samplesOf(ch);
        expect(left.length).toBeGreaterThan(0);
        expect(left.length).toBeLessThan(10);
        // The drag took the end, so the first samples stay.
        expect(left).toEqual(left.map((_, i) => i + 1));
      });
    });

    it("should choose a range on a click on it", async () => {
      const { ch, between } = await createWritten();
      const range = await createTestRange(client, {
        timeRange: between(2, 8),
      });
      await open({ channels: [ch.key] });
      const surface = await findSurface();
      const label = await screen.findByText(range.name);
      const box = label.getBoundingClientRect();
      const at = {
        clientX: box.left + box.width / 2,
        clientY: box.top + box.height / 2,
        pointerId: 1,
        button: 0,
      };
      fireEvent.pointerDown(surface, at);
      fireEvent.pointerUp(surface, at);
      await pressDelete();
      await expectSamples(ch, [1, 8, 9, 10]);
    });
  });

  describe("video", () => {
    const KEPT = /^Video channels keep the frames/;

    it("should say that it keeps frames only for a time that has an end", async () => {
      const { ch, between } = await createWritten();
      const [video, range] = await Promise.all([
        client.channels.create({
          name: uniqueName("video"),
          dataType: DataType.VIDEO,
        }),
        createTestRange(client, { timeRange: between(1, 8) }),
      ]);
      await open({ channels: [ch.key, video.key], range: range.key });
      expect(await screen.findByText(KEPT)).toBeTruthy();
      await choose("All time");
      await findSizedDelete();
      await waitFor(() => expect(screen.queryByText(KEPT)).toBeNull());
    });
  });
});

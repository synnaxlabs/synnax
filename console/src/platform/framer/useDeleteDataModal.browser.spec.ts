// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  channel,
  DataType,
  framer,
  type ranger,
  type SynnaxParams,
} from "@synnaxlabs/client";
import {
  createRequestHold,
  createTestClient,
  failRequests,
  requestsTo,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { disableActEnvironment } from "@synnaxlabs/lyra/testutil";
import { sleep, TimeRange, TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { cacheFolders, searchChooser } from "@/platform/channel/testutil";
import { Framer } from "@/platform/framer";
import {
  chooseTime,
  click,
  clickRange,
  drag,
  findSurface,
  type PointerAt,
  type Surface,
  typeTime,
} from "@/platform/framer/testutil";
import {
  findButton,
  type ModalOpenerHandle,
  pressEscape,
  pressSubmit,
  renderModalOpener,
  type RenderModalOpenerOptions,
} from "@/platform/modals/testutil";
import { createTestRange } from "@/platform/range/testutil";
import {
  createTestSavedData,
  type TestSavedData,
} from "@/platform/saved-data/testutil";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  getIconButton,
  resizePage,
} from "@/testutil";

const client = createTestClient();

type Params = Parameters<ReturnType<typeof Framer.useDeleteDataModal>>[0];

const open = async (
  params: Params,
  options: RenderModalOpenerOptions = {},
): Promise<ModalOpenerHandle<void>> => {
  // The browser opens at the size of a phone, where the timeline sits below the list.
  await resizePage(1440, 900);
  const handle = await renderModalOpener(Framer.useDeleteDataModal, [params], {
    client,
    ...options,
  });
  await screen.findByRole("checkbox", { name: "Select All channels" });
  return handle;
};

const createWritten = async (init?: Partial<channel.New>): Promise<TestSavedData> =>
  await createTestSavedData(client, init);

const samplesOf = async ({ key }: channel.Channel): Promise<number[]> =>
  Array.from(await client.read(TimeRange.MAX, key)).map(Number);

const expectSamples = async (ch: channel.Channel, samples: number[]): Promise<void> =>
  await waitFor(async () => expect(await samplesOf(ch)).toEqual(samples));

const getSizedDelete = (): HTMLElement => {
  const button = findButton(/^Delete \d/);
  expect(button.getAttribute("aria-disabled")).toBeNull();
  return button;
};

/** Waits until the delete button shows the size and takes a click or its shortcut. */
const findSizedDelete = async (): Promise<HTMLElement> => {
  const button = await waitFor(getSizedDelete);
  // The shortcut registers in an effect, after the button shows.
  await act(async () => {});
  return button;
};

const isDisabled = (button: HTMLElement): boolean =>
  button.getAttribute("aria-disabled") === "true";

const pressDelete = async (): Promise<void> => {
  // One step, because each new size disables the button for a moment.
  await waitFor(() => {
    fireEvent.click(getSizedDelete());
  });
  await waitFor(() => expect(screen.queryByText("This cannot be undone.")).toBeNull());
};

describe("useDeleteDataModal", () => {
  it("should not let the user delete before a time is chosen", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    expect(await screen.findByText(/^1 channel with 160 B of saved data/)).toBeTruthy();
    expect(findButton("Delete").getAttribute("aria-disabled")).toEqual("true");
    await chooseTime("All time");
    expect((await findSizedDelete()).textContent).toContain("Delete 160 B");
  });

  it("should show the year of data from another year", async () => {
    const { ch, at } = await createWritten();
    await open({ channels: [ch.key] });
    const day = `${at(1).toString("date", "local")}, ${at(1).localYear}`;
    expect(
      await screen.findByText(new RegExp(`saved data, on ${day}\\.`)),
    ).toBeTruthy();
  });

  it("should delete all the data of the chosen channels alone", async () => {
    const [{ ch }, { ch: other }] = await Promise.all([
      createWritten(),
      createWritten(),
    ]);
    await open({ channels: [ch.key] });
    await chooseTime("All time");
    await pressDelete();
    await expectSamples(ch, []);
    expect(await samplesOf(other)).toHaveLength(10);
  });

  it("should delete on the shortcut that the button shows", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("All time");
    await findSizedDelete();
    await act(async () => {
      pressSubmit();
    });
    await expectSamples(ch, []);
  });

  it("should not let the user delete until the size is that of the new time", async () => {
    const { ch, between } = await createWritten();
    const range = await createTestRange(client, { timeRange: between(3, 5) });
    await open({ channels: [ch.key], range: range.key });
    expect((await findSizedDelete()).textContent).toContain("Delete 32 B");
    await chooseTime("All time");
    expect(isDisabled(findButton(/^Delete \d/))).toBe(true);
    expect((await findSizedDelete()).textContent).toContain("Delete 160 B");
  });

  it("should ask for the size again when the user comes back to a time", async () => {
    const { ch, at } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("All time");
    await findSizedDelete();
    await chooseTime("Between");
    expect(isDisabled(findButton("Delete"))).toBe(true);
    await client.write(at(11), { time: [at(11)], [ch.key]: [11] });
    await chooseTime("All time");
    expect((await findSizedDelete()).textContent).toContain("Delete 176 B");
  });

  it("should delete the data between two typed times", async () => {
    const { ch, at } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("Between");
    await typeTime(await screen.findByText("Set a start time"), at(3));
    await typeTime(await screen.findByText("Set an end time"), at(6));
    await pressDelete();
    await expectSamples(ch, [1, 2, 6, 7, 8, 9, 10]);
  });

  it("should follow a time that changes by one nanosecond", async () => {
    const { ch, at } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("Between");
    await typeTime(await screen.findByText("Set a start time"), at(3));
    await typeTime(await screen.findByLabelText("End time"), at(6));
    expect((await findSizedDelete()).textContent).toContain("Delete 48 B");
    await typeTime(
      await screen.findByLabelText("End time"),
      at(6).add(TimeSpan.NANOSECOND),
    );
    expect(await screen.findByText("Delete 64 B")).toBeTruthy();
  });

  it("should not take an end that is before the start", async () => {
    const { ch, at } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("Between");
    await typeTime(await screen.findByText("Set a start time"), at(6));
    await typeTime(await screen.findByText("Set an end time"), at(3));
    expect(
      await screen.findByText("The end time is before the start time"),
    ).toBeTruthy();
    expect(isDisabled(findButton("Delete"))).toBe(true);
  });

  it("should say what it deleted, or that the delete failed", async () => {
    const { ch } = await createWritten();
    let statuses: Status.NotificationSpec[] = [];
    const extra = createElement(CaptureStatuses, {
      onStatuses: (next) => (statuses = next),
    });
    let fails = true;
    failRequests(client, (t) => fails && t === "/frame/delete", new Error("disk gone"));
    const { reopen } = await open({ channels: [ch.key] }, { extra });
    await chooseTime("All time");
    await pressDelete();
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: ch.name,
          message: "Failed to delete saved data",
          description:
            "Some of it may be gone. Delete it again to take the rest. Disk gone",
        }),
      ),
    );
    expect(await samplesOf(ch)).toHaveLength(10);
    fails = false;
    reopen();
    await chooseTime("All time");
    await pressDelete();
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "success",
          name: ch.name,
          message: "Deleted 160 B of saved data",
        }),
      ),
    );
  });

  it("should not say that data may be gone when the Core denies the delete", async () => {
    const { ch } = await createWritten();
    let statuses: Status.NotificationSpec[] = [];
    const extra = createElement(CaptureStatuses, {
      onStatuses: (next) => (statuses = next),
    });
    failRequests(client, "/frame/delete", new AccessDeniedError("not allowed"));
    await open({ channels: [ch.key] }, { extra });
    await chooseTime("All time");
    await pressDelete();
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: ch.name,
          message: "Failed to delete saved data",
          description: "Not allowed",
        }),
      ),
    );
  });

  it("should delete nothing when the user leaves", async () => {
    const { ch } = await createWritten();
    await open({ channels: [ch.key] });
    await chooseTime("All time");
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
    await chooseTime("All time");
    await waitFor(() => expect(screen.getAllByText(range.name)).toHaveLength(2));
    fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
    await screen.findByText("Kept");
    await pressDelete();
    await expectSamples(ch, [3, 4]);
  });

  it("should follow a range that someone creates and then resizes", async () => {
    const { ch, between } = await createWritten();
    const first = await createTestRange(client, { timeRange: between(1, 2) });
    await open({ channels: [ch.key] });
    await chooseTime("All time");
    await waitFor(() => expect(screen.getAllByText(first.name)).toHaveLength(2));
    fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
    await screen.findByText("Kept");
    const range = await createTestRange(client, { timeRange: between(3, 5) });
    await waitFor(() => expect(screen.getAllByText(range.name)).toHaveLength(2));
    await waitFor(() => findButton("Delete 112 B"));
    await client.ranges.setTimeRange(range.key, between(3, 7));
    await waitFor(() => findButton("Delete 80 B"));
    await pressDelete();
    await expectSamples(ch, [1, 3, 4, 5, 6]);
  });

  describe("while the Core has not saved a change to a range", () => {
    const setup = async () => {
      const { ch, between } = await createWritten();
      const range = await createTestRange(client, { timeRange: between(3, 5) });
      const hold = createRequestHold((t) => /\/range\/(dispatch|delete)$/.test(t));
      const previewed = vi.fn();
      const slow = createTestClient({
        middleware: [
          hold.middleware,
          async (ctx, next) => {
            const res = await next(ctx);
            if (ctx.target.endsWith("/frame/delete/preview")) previewed();
            return res;
          },
        ],
      });
      await open({ channels: [ch.key] }, { client: slow });
      await chooseTime("All time");
      await waitFor(() => expect(screen.getAllByText(range.name)).toHaveLength(2));
      fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
      await waitFor(() => findButton("Delete 128 B"));
      hold.engage();
      previewed.mockClear();
      /** Waits until the dialog has read the sizes that the Core held before. */
      const readOld = async (): Promise<void> =>
        // The source reads one preview, and the loss two.
        await waitFor(() => expect(previewed).toHaveBeenCalledTimes(3));
      return { slow, range, between, hold, readOld };
    };

    it("should show the size after a resize once the Core saves it", async () => {
      const { slow, range, between, hold, readOld } = await setup();
      const resized = slow.ranges.setTimeRange(range.key, between(3, 7));
      await readOld();
      hold.release();
      await resized;
      await waitFor(() => findButton("Delete 96 B"));
    });

    it("should show the size after a move out of the data once the Core saves it", async () => {
      const { slow, range, between, hold, readOld } = await setup();
      const moved = slow.ranges.setTimeRange(range.key, between(30, 40));
      await readOld();
      hold.release();
      await moved;
      await waitFor(() => findButton("Delete 160 B"));
    });

    it("should show the size after a delete once the Core saves it", async () => {
      const { slow, range, hold, readOld } = await setup();
      const deleted = slow.ranges.delete(range.key);
      await readOld();
      hold.release();
      await deleted;
      await waitFor(() => findButton("Delete 160 B"));
    });
  });

  describe("while the dialog is open", () => {
    const refresh = () => TimeSpan.milliseconds(5);

    it("should count the samples that arrive", async () => {
      const { ch, at } = await createWritten();
      await open({ channels: [ch.key], refresh });
      expect(
        await screen.findByText(/^1 channel with 160 B of saved data/),
      ).toBeTruthy();
      await client.write(at(11), { time: [at(11)], [ch.key]: [11] });
      expect(
        await screen.findByText(/^1 channel with 176 B of saved data/),
      ).toBeTruthy();
      await chooseTime("All time");
      await waitFor(() => findButton("Delete 176 B"));
      await client.write(at(12), { time: [at(12)], [ch.key]: [12] });
      await waitFor(() => findButton("Delete 192 B"));
    });

    it("should let the user delete while it reads the data again", async () => {
      const { ch } = await createWritten();
      const hold = createRequestHold((t) => t.endsWith("/frame/delete/preview"));
      const held = vi.fn();
      const slow = createTestClient({
        middleware: [
          async (ctx, next) => {
            if (ctx.target.endsWith("/frame/delete/preview")) held();
            return await next(ctx);
          },
          hold.middleware,
        ],
      });
      await open({ channels: [ch.key], refresh }, { client: slow });
      await chooseTime("All time");
      await findSizedDelete();
      hold.engage();
      held.mockClear();
      // The source reads one preview, and the loss two.
      await waitFor(() => expect(held.mock.calls.length).toBeGreaterThanOrEqual(3));
      expect(isDisabled(findButton("Delete 160 B"))).toBe(false);
      hold.release();
      await pressDelete();
      await expectSamples(ch, []);
    });

    it("should show no size of timestamps when data comes in between two reads", async () => {
      const { ch, at } = await createWritten();
      const hold = createRequestHold((t) => t.endsWith("/frame/disk-usage"));
      const previewed = vi.fn();
      const slow = createTestClient({
        middleware: [
          async (ctx, next) => {
            const res = await next(ctx);
            if (ctx.target.endsWith("/frame/delete/preview")) previewed();
            return res;
          },
          hold.middleware,
        ],
      });
      hold.engage();
      await open({ channels: [ch.key] }, { client: slow });
      await waitFor(() => expect(previewed).toHaveBeenCalled());
      // The values alone then take more than the 160 B of the preview.
      const seconds = Array.from({ length: 20 }, (_, i) => i + 11);
      await client.write(at(11), { time: seconds.map(at), [ch.key]: seconds });
      hold.release();
      const total = await screen.findByText(/^1 channel with 160 B of saved data/);
      expect(total.textContent).not.toContain("timestamps");
    });

    it("should keep the time and the view, and add the new bar", async () => {
      const { ch, at, between } = await createWritten();
      await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
      // The view is the range, with its own length on each side, so to second 28.
      const range = await createTestRange(client, { timeRange: between(4, 16) });
      await open({ channels: [ch.key], range: range.key, refresh });
      await waitFor(() => findButton("Delete 112 B"));
      await screen.findByText("Saved data per second");
      const { surface, at: over } = await findSurface();
      const labels = (): string[] =>
        Array.from(surface.querySelectorAll("text"), (el) => el.textContent ?? "");
      const before = labels();
      await client.write(at(12), { time: [at(12)], [ch.key]: [12] });
      await waitFor(() => findButton("Delete 128 B"));
      // The view is seconds -8 to 28, and the axis takes the first 6 % of the width.
      const part = 0.06 + (0.94 * (12.5 + 8)) / 36;
      await waitFor(() => {
        fireEvent.pointerMove(surface, over(part));
        expect(screen.getByText("16 B saved")).toBeTruthy();
      });
      expect(labels()).toEqual(before);
    });

    it("should load the ranges near the data once, and not again for new data", async () => {
      const { ch, at } = await createWritten();
      const send = spyOnSend(client);
      onTestFinished(() => send.mockRestore());
      await open({ channels: [ch.key], refresh });
      await chooseTime("All time");
      await findSizedDelete();
      await client.write(at(11), { time: [at(11)], [ch.key]: [11] });
      await waitFor(() => findButton("Delete 176 B"));
      const times = requestsTo(send, "/range/retrieve")
        .map((req) => (req as ranger.RetrieveRequest).where?.overlaps)
        .filter((time) => time != null);
      // The client can read a list again for its own reasons, but not for another time.
      expect(new Set(times.map((time) => time.toString())).size).toBe(1);
      expect(times[0].end.beforeEq(at(11).add(TimeSpan.HOUR))).toBe(true);
    });

    it("should keep the size when a later read fails, and say so", async () => {
      const { ch, at } = await createWritten();
      let fails = false;
      failRequests(
        client,
        (t) => fails && t === "/frame/delete/preview",
        new Error("the records are gone"),
      );
      await open({ channels: [ch.key], refresh });
      await chooseTime("All time");
      await findSizedDelete();
      fails = true;
      expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
      expect(isDisabled(findButton("Delete 160 B"))).toBe(false);
      expect(screen.getByRole("group", { name: "Saved data over time" })).toBeTruthy();
      fails = false;
      await client.write(at(11), { time: [at(11)], [ch.key]: [11] });
      await waitFor(() => findButton("Delete 176 B"));
      await waitFor(() =>
        expect(screen.queryByText("Failed to read the saved data")).toBeNull(),
      );
    });
  });

  describe("when the user confirms", () => {
    const PREVIEW = "/frame/delete/preview";
    const DELETE = /\/frame\/delete(\/outside-ranges)?$/;
    // No refresh in a spec, so the dialog learns of new data only when it checks.
    const refresh = () => TimeSpan.HOUR;

    /** Opens the dialog on all time, with a hold on each read of a delete preview. */
    const setup = async (init: { range?: [number, number]; hidden?: boolean } = {}) => {
      const data = await createWritten();
      const range =
        init.range == null
          ? undefined
          : await createTestRange(client, { timeRange: data.between(...init.range) });
      const hold = createRequestHold((t) => t.endsWith(PREVIEW));
      const asked = vi.fn();
      const answered = vi.fn();
      const deleted = vi.fn();
      const params = {
        middleware: [
          async (ctx, next) => {
            if (DELETE.test(ctx.target)) deleted();
            if (!ctx.target.endsWith(PREVIEW)) return await next(ctx);
            asked();
            const res = await next(ctx);
            answered();
            return res;
          },
          hold.middleware,
        ],
      } satisfies Partial<SynnaxParams>;
      const viewer =
        init.hidden === true
          ? await createTestClientWithGrants(
              client,
              {
                retrieve: [channel.TYPE_RESOURCE_ID],
                delete: [framer.TYPE_RESOURCE_ID],
              },
              params,
            )
          : createTestClient(params);
      await open({ channels: [data.ch.key], refresh }, { client: viewer });
      await chooseTime("All time");
      await findSizedDelete();
      /** Clicks delete with its check held, and waits until the check is sent. */
      const clickHeld = async (): Promise<void> => {
        const button = await findSizedDelete();
        hold.engage();
        asked.mockClear();
        answered.mockClear();
        fireEvent.click(button);
        await waitFor(() => expect(asked).toHaveBeenCalledTimes(2));
      };
      /** Lets the held check end, and what comes after it run. */
      const settle = async (): Promise<void> => {
        hold.release();
        await waitFor(() => expect(answered).toHaveBeenCalledTimes(2));
        // A delete would go out in the tasks after the answers.
        await client.channels.retrieve([data.ch.key]);
        await act(async () => {});
      };
      return { ...data, viewer, range, hold, deleted, clickHeld, settle };
    };

    /** Writes samples from another client, one each second. */
    const write = async (
      { ch, at }: Pick<TestSavedData, "ch" | "at">,
      from: number,
      count: number,
    ): Promise<void> => {
      const seconds = Array.from({ length: count }, (_, i) => from + i);
      await client.write(at(from), { time: seconds.map(at), [ch.key]: seconds });
    };

    const clickDelete = async (): Promise<void> => {
      fireEvent.click(await findSizedDelete());
    };

    it("should read the sizes again before it deletes", async () => {
      const { ch, deleted, clickHeld, settle } = await setup();
      await clickHeld();
      expect(isDisabled(findButton(/^Delete/))).toBe(true);
      expect(deleted).not.toHaveBeenCalled();
      await settle();
      await waitFor(() => expect(deleted).toHaveBeenCalledOnce());
      await expectSamples(ch, []);
    });

    it("should show the new size and ask once more when much data came in", async () => {
      const { deleted, ...data } = await setup();
      await write(data, 11, 10);
      await clickDelete();
      expect(
        await screen.findByText("There is more to delete than the 160 B you saw"),
      ).toBeTruthy();
      await waitFor(() => findButton("Delete 320 B"));
      expect(deleted).not.toHaveBeenCalled();
      // A writer that never stops must not make the dialog ask forever.
      await write(data, 21, 20);
      await clickDelete();
      await expectSamples(data.ch, []);
    });

    it("should delete at once when little data came in", async () => {
      const { deleted, ...data } = await setup();
      await write(data, 11, 1);
      await clickDelete();
      await expectSamples(data.ch, []);
      expect(deleted).toHaveBeenCalledOnce();
    });

    it("should ask once more when a range that the user did not see loses data", async () => {
      const { ch, between, hold, deleted } = await setup();
      const button = await findSizedDelete();
      // The dialog follows the ranges, so the hold keeps the new one off the screen.
      hold.engage();
      const range = await createTestRange(client, { timeRange: between(3, 5) });
      fireEvent.click(button);
      hold.release();
      expect(await screen.findByText("Another range now loses data")).toBeTruthy();
      await waitFor(() => expect(screen.getAllByText(range.name)).toHaveLength(2));
      expect(deleted).not.toHaveBeenCalled();
      await clickDelete();
      await expectSamples(ch, []);
    });

    it("should ask once more when a range no longer keeps its data", async () => {
      const { ch, range, hold, deleted } = await setup({ range: [3, 5] });
      if (range == null) throw new Error("the setup made no range");
      fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
      const button = await waitFor(() => findButton("Delete 128 B"));
      hold.engage();
      await client.ranges.delete(range.key);
      fireEvent.click(button);
      hold.release();
      expect(
        await screen.findByText("A range no longer keeps all of its data"),
      ).toBeTruthy();
      await waitFor(() => findButton("Delete 160 B"));
      expect(deleted).not.toHaveBeenCalled();
      expect(await samplesOf(ch)).toHaveLength(10);
    });

    it("should read the timeline again when it asks once more", async () => {
      const { viewer, ...data } = await setup();
      const send = spyOnSend(viewer);
      onTestFinished(() => send.mockRestore());
      await write(data, 11, 10);
      await clickDelete();
      expect(await screen.findByText(/^There is more to delete than the/)).toBeTruthy();
      // The bars go to the end of the data, so only their read asks for the new time.
      const end = data.at(20).valueOf();
      await waitFor(() => {
        const reads = requestsTo(
          send,
          "/frame/disk-usage",
        ) as framer.DiskUsageRequest[];
        const times = reads.flatMap(({ timeRanges }) => timeRanges);
        expect(times.some((tr) => tr.end.valueOf() > end)).toBe(true);
      });
    });

    it("should not take the second click of a double click as the answer", async () => {
      const { deleted, ...data } = await setup();
      await write(data, 11, 10);
      await clickDelete();
      expect(await screen.findByText(/^There is more to delete than the/)).toBeTruthy();
      fireEvent.click(await findSizedDelete(), { detail: 2 });
      await client.channels.retrieve([data.ch.key]);
      await act(async () => {});
      expect(deleted).not.toHaveBeenCalled();
      expect(isDisabled(findButton("Delete 320 B"))).toBe(false);
      fireEvent.click(findButton("Delete 320 B"), { detail: 1 });
      await expectSamples(data.ch, []);
    });

    it("should forget what it asked when the user chooses another time", async () => {
      const { deleted, ...data } = await setup();
      await write(data, 11, 10);
      await clickDelete();
      expect(await screen.findByText(/^There is more to delete than the/)).toBeTruthy();
      await chooseTime("Between");
      await chooseTime("All time");
      await waitFor(() => findButton("Delete 320 B"));
      expect(screen.getByText("This cannot be undone.")).toBeTruthy();
      await write(data, 21, 20);
      await clickDelete();
      expect(
        await screen.findByText("There is more to delete than the 320 B you saw"),
      ).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
    });

    it("should ask about a larger size also after it asked about a range", async () => {
      const { hold, deleted, ...data } = await setup();
      const button = await findSizedDelete();
      hold.engage();
      await createTestRange(client, { timeRange: data.between(3, 5) });
      fireEvent.click(button);
      hold.release();
      expect(await screen.findByText("Another range now loses data")).toBeTruthy();
      await write(data, 11, 10);
      await clickDelete();
      expect(await screen.findByText(/^There is more to delete than the/)).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
      await write(data, 21, 20);
      await clickDelete();
      await expectSamples(data.ch, []);
    });

    it("should ask once more when a range that the user cannot see loses data", async () => {
      const { ch, between, deleted } = await setup({ hidden: true });
      await createTestRange(client, { timeRange: between(3, 5) });
      await clickDelete();
      expect(await screen.findByText("Another range now loses data")).toBeTruthy();
      expect(screen.getByText("1 range that you cannot see")).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
      await clickDelete();
      await expectSamples(ch, []);
    });

    it("should ask once more when a range that the user cannot see is gone", async () => {
      const { ch, range, deleted } = await setup({ range: [3, 5], hidden: true });
      if (range == null) throw new Error("the setup made no range");
      fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
      await waitFor(() => findButton("Delete 128 B"));
      await client.ranges.delete(range.key);
      await clickDelete();
      expect(
        await screen.findByText("A range no longer keeps all of its data"),
      ).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
      expect(await samplesOf(ch)).toHaveLength(10);
    });

    it("should say that nothing is left when someone else deleted the data", async () => {
      const { ch, deleted } = await setup();
      await client.delete(ch.key, TimeRange.MAX);
      await clickDelete();
      expect(
        await screen.findByText("Nothing to delete. No saved data at this time."),
      ).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
    });

    it("should delete nothing when the user cancels during the check", async () => {
      const { ch, deleted, clickHeld, settle } = await setup();
      await clickHeld();
      fireEvent.click(findButton("Cancel"));
      await waitFor(() =>
        expect(screen.queryByText("This cannot be undone.")).toBeNull(),
      );
      await settle();
      expect(deleted).not.toHaveBeenCalled();
      expect(await samplesOf(ch)).toHaveLength(10);
    });

    it("should delete nothing when the user changes the time during the check", async () => {
      const { ch, deleted, clickHeld, settle } = await setup();
      await clickHeld();
      await chooseTime("Between");
      await settle();
      expect(deleted).not.toHaveBeenCalled();
      expect(screen.getByText("This cannot be undone.")).toBeTruthy();
      expect(await samplesOf(ch)).toHaveLength(10);
    });

    it("should say why the check failed, and check again on the next click", async () => {
      const { ch, viewer, deleted } = await setup();
      let fails = true;
      failRequests(
        viewer,
        (t) => fails && t === PREVIEW,
        new Error("the disk is gone"),
      );
      await clickDelete();
      expect(
        await screen.findByText("Failed to check what will be deleted"),
      ).toBeTruthy();
      expect(screen.getByText("The disk is gone")).toBeTruthy();
      expect(deleted).not.toHaveBeenCalled();
      fails = false;
      await clickDelete();
      await expectSamples(ch, []);
    });
  });

  it("should keep the bars when their read after new data fails", async () => {
    const { ch, at, between } = await createWritten();
    await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
    const range = await createTestRange(client, { timeRange: between(4, 16) });
    let fails = false;
    failRequests(
      client,
      (target, req) =>
        fails &&
        target === "/frame/disk-usage" &&
        (req as framer.DiskUsageRequest).timeRanges.length > 0,
      new Error("the records are gone"),
    );
    const refresh = () => TimeSpan.milliseconds(5);
    await open({ channels: [ch.key], range: range.key, refresh });
    await screen.findByText("Saved data per second");
    const { surface, at: over } = await findSurface();
    fails = true;
    await client.write(at(12), { time: [at(12)], [ch.key]: [12] });
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    // Second 8.5 of a view of seconds -8 to 28.
    fireEvent.pointerMove(surface, over(0.06 + (0.94 * (8.5 + 8)) / 36));
    expect(await screen.findByText("16 B saved")).toBeTruthy();
  });

  it("should have nothing to delete when ranges keep all the data", async () => {
    const { ch, between } = await createWritten();
    await createTestRange(client, { timeRange: between(0, 11) });
    await open({ channels: [ch.key] });
    await chooseTime("All time");
    await findSizedDelete();
    fireEvent.click(screen.getByRole("checkbox", { name: "Keep ranges" }));
    expect(
      await screen.findByText("All of the data at this time is in ranges."),
    ).toBeTruthy();
    expect(isDisabled(findButton("Delete"))).toBe(true);
  });

  it("should count only a channel that saves data now as live", async () => {
    const [first, last] = (
      await Promise.all([createWritten(), createWritten()])
    ).toSorted((a, b) => Number(a.at(0).valueOf() - b.at(0).valueOf()));
    await open(
      { channels: [first.ch.key, last.ch.key] },
      { clock: () => first.at(12) },
    );
    await chooseTime("All time");
    expect(
      await screen.findByText("1 channel is live. It keeps saving new data."),
    ).toBeTruthy();
  });

  it("should start with the time of a range, in every channel", async () => {
    const { ch, between } = await createWritten();
    const range = await createTestRange(client, {
      timeRange: between(3, 5),
    });
    await open({ range: range.key });
    await searchChooser(ch.name);
    const match = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: "Select 1 match",
    });
    expect(match.checked).toBe(true);
    // The specs share the Core, so this one leaves only its own channel chosen.
    fireEvent.click(findButton(/^[\d,]+ selected$/));
    await waitFor(() => expect(match.checked).toBe(false));
    fireEvent.click(match);
    await waitFor(() => expect(screen.getByText("1 selected")).toBeTruthy());
    expect((await findSizedDelete()).textContent).toContain("Delete 32 B");
    await pressDelete();
    await expectSamples(ch, [1, 2, 5, 6, 7, 8, 9, 10]);
  });

  it("should start with the time that it opens on, and show it up close", async () => {
    const { ch, at, between } = await createWritten();
    await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
    await open({ channels: [ch.key], timeRange: between(3, 5) });
    expect((await findSizedDelete()).textContent).toContain("Delete 32 B");
    // With all the time in view, each bar would be a few seconds or more.
    expect(await screen.findByText("Saved data per second")).toBeTruthy();
    await pressDelete();
    await expectSamples(ch, [1, 2, 5, 6, 7, 8, 9, 10, 11]);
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

  it("should start with a folder that is newer than the cached folders", async () => {
    const viewer = createTestClient();
    await cacheFolders(viewer);
    const folder = await client.groups.create({
      name: uniqueName("folder"),
      scope: "channel",
    });
    await createWritten({ group: folder.key });
    await open({ folders: [folder.key] }, { client: viewer });
    expect(await screen.findByText("1 selected")).toBeTruthy();
  });

  it("should leave out a channel that joins the folder later", async () => {
    const folder = await client.groups.create({
      name: uniqueName("folder"),
      scope: "channel",
    });
    const { ch } = await createWritten({ group: folder.key });
    await open({ folders: [folder.key] });
    expect(await screen.findByText("1 selected")).toBeTruthy();
    const { ch: late } = await createWritten({ group: folder.key });
    await searchChooser(late.name);
    const match = await screen.findByRole<HTMLInputElement>("checkbox", {
      name: "Select 1 match",
    });
    expect(match.checked).toBe(false);
    await chooseTime("All time");
    await pressDelete();
    await expectSamples(ch, []);
    expect(await samplesOf(late)).toHaveLength(10);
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
    let fails = true;
    failRequests(
      client,
      (target) => fails && target === "/frame/delete/preview",
      new Error("the records are gone"),
    );
    await open({ channels: [ch.key] });
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    expect(screen.getByText("The records are gone")).toBeTruthy();
    fails = false;
    fireEvent.click(findButton("Try again"));
    expect(await screen.findByText(/^1 channel with 160 B of saved data/)).toBeTruthy();
    expect(screen.queryByText("Failed to read the saved data")).toBeNull();
  });

  it("should let a user delete data that they cannot read", async () => {
    const { ch } = await createWritten();
    // The Core refuses to measure the channel, and leaves it out when asked for all.
    failRequests(
      client,
      (target, req) =>
        target === "/frame/disk-usage" &&
        (req as framer.DiskUsageRequest).keys.length > 0,
      new Error("access denied"),
    );
    await open({ channels: [ch.key] });
    expect(await screen.findByText("Access denied")).toBeTruthy();
    await chooseTime("All time");
    expect(await screen.findByText("will be deleted")).toBeTruthy();
    await pressDelete();
    await expectSamples(ch, []);
  });

  it("should not let a user delete who may only read", async () => {
    const { ch } = await createWritten();
    const reader = await createTestClientWithGrants(client, {
      retrieve: [channel.TYPE_RESOURCE_ID],
    });
    await open({ channels: [ch.key] }, { client: reader });
    await chooseTime("All time");
    await waitFor(() =>
      expect(screen.getAllByText("Failed to read the saved data")).toHaveLength(2),
    );
    expect(isDisabled(findButton("Delete"))).toBe(true);
    // The lower card pads what it holds, which must not be the button.
    const [first, second] = screen.getAllByText("Try again");
    expect(first.closest("button")?.offsetHeight).toEqual(
      second.closest("button")?.offsetHeight,
    );
  });

  describe("timeline", () => {
    /** Waits for the samples that a delete at one end leaves: some, and not all. */
    const findLeft = async (ch: channel.Channel): Promise<number[]> =>
      await waitFor(async () => {
        const samples = await samplesOf(ch);
        expect(samples.length).toBeGreaterThan(0);
        expect(samples.length).toBeLessThan(10);
        return samples;
      });

    it("should choose the time that the user drags over", async () => {
      const { ch } = await createWritten();
      await open({ channels: [ch.key] });
      drag(await findSurface(), 0.5, 0.99);
      await pressDelete();
      // The drag took the end, so the first samples stay.
      const left = await findLeft(ch);
      expect(left).toEqual(left.map((_, i) => i + 1));
    });

    it("should ask what a drag takes once it rests, not on each move", async () => {
      const { ch } = await createWritten();
      let previews = 0;
      const counted = createTestClient({
        middleware: [
          async (ctx, next) => {
            if (ctx.target.endsWith("/frame/delete/preview")) previews++;
            return await next(ctx);
          },
        ],
      });
      await open({ channels: [ch.key] }, { client: counted });
      const { surface, at } = await findSurface();
      previews = 0;
      fireEvent.pointerDown(surface, at(0.2));
      for (let part = 0.3; part < 0.9; part += 0.03) {
        fireEvent.pointerMove(surface, at(part));
        // A browser sends each move in a task of its own.
        await act(async () => await sleep.sleep(1));
      }
      fireEvent.pointerUp(surface, at(0.9));
      await findSizedDelete();
      // Two for each of the 20 moves is 40. A slow machine can rest during the drag.
      expect(previews).toBeLessThan(20);
    });

    it("should move only the edge that the user drags", async () => {
      const { ch } = await createWritten();
      await open({ channels: [ch.key] });
      const surface = await findSurface();
      drag(surface, 0.3, 0.5);
      await findSizedDelete();
      drag(surface, 0.5, 0.99);
      await pressDelete();
      const left = await findLeft(ch);
      expect(left).toEqual(left.map((_, i) => i + 1));
      // A new time from the middle would leave the samples of the first drag.
      expect(left.length).toBeLessThan(4);
    });

    it("should hold the view still while the user drags in a range", async () => {
      const { ch, at, between } = await createWritten();
      await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
      const range = await createTestRange(client, { timeRange: between(4, 6) });
      await open({ channels: [ch.key], range: range.key });
      // The bars stand for a second each once the view is the range, with 5 seconds on
      // each side of it.
      await screen.findByText("Saved data per second");
      const { surface, at: over } = await findSurface();
      fireEvent.pointerDown(surface, over(0.2));
      for (const part of [0.3, 0.45, 0.6]) {
        fireEvent.pointerMove(surface, over(part));
        await findSizedDelete();
      }
      fireEvent.pointerUp(surface, over(0.6));
      await pressDelete();
      const left = await waitFor(async () => {
        const samples = await samplesOf(ch);
        expect(samples.length).toBeLessThan(11);
        return samples;
      });
      expect(left).toEqual(expect.arrayContaining([8, 9, 10, 11]));
      expect(left).not.toContain(4);
    });

    it("should choose the time of a bar on a click on it", async () => {
      const { ch } = await createWritten();
      await open({ channels: [ch.key] });
      const { surface, at } = await findSurface();
      click(surface, at(0.5));
      await pressDelete();
      expect(await findLeft(ch)).toHaveLength(9);
    });

    it("should set only the end of a time that has no start", async () => {
      const { ch } = await createWritten();
      await open({ channels: [ch.key] });
      await chooseTime("Before");
      const { surface, at } = await findSurface();
      click(surface, at(0.5));
      await pressDelete();
      const left = await findLeft(ch);
      expect(left).toEqual(left.map((_, i) => 11 - left.length + i));
    });

    it("should choose a range on a click on it", async () => {
      const { ch, between } = await createWritten();
      const range = await createTestRange(client, {
        timeRange: between(2, 8),
      });
      await open({ channels: [ch.key] });
      await clickRange(await findSurface(), range.name);
      await pressDelete();
      await expectSamples(ch, [1, 8, 9, 10]);
    });

    describe("with no pause between events", () => {
      // React applies the updates of an event in act before the next event. A browser
      // can send the next event sooner, so these specs start each drag with no act.
      disableActEnvironment();

      const send = (surface: HTMLElement, type: string, at: PointerAt): void => {
        surface.dispatchEvent(new PointerEvent(type, { ...at, bubbles: true }));
      };

      interface RangeDrag extends Surface {
        ch: channel.Channel;
      }

      /** Opens the dialog on seconds 4 to 6 of data that goes on to second 1000. */
      const openInRange = async (): Promise<RangeDrag> => {
        const { ch, at, between } = await createWritten();
        await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
        const range = await createTestRange(client, { timeRange: between(4, 6) });
        await open({ channels: [ch.key], range: range.key });
        await screen.findByText("Saved data per second");
        return { ch, ...(await findSurface()) };
      };

      /** Ends the drag in the range, and expects the samples after it to stay. */
      const expectHeld = async ({ ch, surface, at }: RangeDrag): Promise<void> => {
        for (const part of [0.45, 0.6]) {
          fireEvent.pointerMove(surface, at(part));
          await findSizedDelete();
        }
        fireEvent.pointerUp(surface, at(0.6));
        await pressDelete();
        await waitFor(async () => {
          const samples = await samplesOf(ch);
          expect(samples).not.toContain(4);
          expect(samples).toEqual(expect.arrayContaining([8, 9, 10, 11]));
        });
      };

      it("should hold the view still when a drag starts before the effects of a render", async () => {
        const drag = await openInRange();
        const { surface, at } = drag;
        send(surface, "pointerdown", at(0.2));
        await new Promise<void>((resolve) => {
          // It runs right after the render of the first move, before its effects.
          const observer = new MutationObserver(() => {
            observer.disconnect();
            send(surface, "pointermove", at(0.3));
            resolve();
          });
          observer.observe(document.body, {
            subtree: true,
            childList: true,
            attributes: true,
          });
          const start = at(0.2);
          // Too short to start the drag.
          send(surface, "pointermove", { ...start, clientX: start.clientX + 1 });
        });
        await expectHeld(drag);
      });

      it("should stop a zoom on the press that starts a drag", async () => {
        const drag = await openInRange();
        const { surface, at } = drag;
        getIconButton(document, "expand").click();
        send(surface, "pointerdown", at(0.2));
        // Frames enough to move a view that did not stop.
        for (let i = 0; i < 5; i++)
          await new Promise((resolve) => requestAnimationFrame(resolve));
        expect(surface.getAttribute("aria-busy")).toBe("false");
        send(surface, "pointermove", at(0.3));
        await expectHeld(drag);
      });

      /** Opens the dialog on a range that loads when release is called. */
      const openBeforeRange = async () => {
        const { ch, at, between } = await createWritten();
        await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
        const range = await createTestRange(client, { timeRange: between(4, 6) });
        const hold = createRequestHold((t) => t.endsWith("/range/retrieve"));
        hold.engage();
        const slow = createTestClient({ middleware: [hold.middleware] });
        await open({ channels: [ch.key], range: range.key }, { client: slow });
        const surface = await findSurface();
        expect(findButton("Delete").getAttribute("aria-disabled")).toBe("true");
        const release = async (): Promise<void> => {
          hold.release();
          // The size shows once the dialog has the time of the range.
          await findSizedDelete();
        };
        return { ch, release, ...surface };
      };

      it("should hold the view still when the range loads after the press", async () => {
        const { ch, surface, at, release } = await openBeforeRange();
        fireEvent.pointerDown(surface, at(0.99));
        await release();
        // All the samples but the last are in the seconds before this drag.
        fireEvent.pointerMove(surface, at(0.15));
        fireEvent.pointerUp(surface, at(0.15));
        await pressDelete();
        await expectSamples(ch, [1, 2, 3, 4, 5, 6, 7, 8, 9, 10]);
      });

      it("should go to a range that loads in a press that chooses no time", async () => {
        const { surface, at, release } = await openBeforeRange();
        fireEvent.pointerDown(surface, at(0.5));
        await release();
        fireEvent.pointerUp(surface, at(0.5));
        expect(await screen.findByText("Saved data per second")).toBeTruthy();
      });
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
      await chooseTime("All time");
      await findSizedDelete();
      await waitFor(() => expect(screen.queryByText(KEPT)).toBeNull());
    });
  });
});

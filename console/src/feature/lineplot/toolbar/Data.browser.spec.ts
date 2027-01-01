// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, type lineplot, ranger } from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  holdRequests,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Ranger } from "@synnaxlabs/pluto";
import {
  dynamicWindow,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type DragEvent, type ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page } from "vitest/browser";

import { client, renderLinePlot, withChannelMenu } from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import { findDownloadDialog } from "@/platform/framer/testutil";
import { createTestRange } from "@/platform/range/testutil";
import {
  awaitTextEditingElement,
  awaitTextEditingExit,
  commitTextEdit,
  findDialogTriggerByText,
  findTagCloseButton,
  getInputItem,
  openContextMenu,
  pickOption,
  uniqueToken,
} from "@/testutil";

// A separate client reads what the Core saved, not the rendering client's cache.
const reader = createTestClient();

const renderData = async (ranges?: lineplot.New["ranges"], now?: TimeStamp) => {
  const handle = await renderLinePlot(Toolbar, {
    linePlot: ranges === undefined ? {} : { ranges },
    now,
  });
  await screen.findByText("Ranges");
  return handle;
};

// The day words depend on today, so the specs that read them fix the Console's now.
const NOW = new TimeStamp(new Date(2026, 10, 3, 15, 0));

const renderAtNow = async (ranges: lineplot.New["ranges"]) =>
  await renderData(ranges, NOW);

const rolling = (span: TimeSpan): ranger.Ref => ({
  variant: "window",
  window: dynamicWindow(span),
});

const label = (span: TimeSpan): string => span.toString();

const SEARCH_PLACEHOLDER = "Search ranges or type a duration or time";

const openSearch = (): HTMLElement => {
  fireEvent.click(screen.getByRole("button", { name: "Ranges" }));
  return screen.getByPlaceholderText(SEARCH_PLACEHOLDER);
};

const search = (term: string): void => {
  fireEvent.change(openSearch(), { target: { value: term } });
};

// A duration also searches the Core's ranges, so the live option is found by its
// text.
const liveOption = (): HTMLElement =>
  screen.getByRole("option", { name: /Live window/ });

// The rolling window's tag shows its span too, so a preset is told apart by its toggle.
const clickPreset = (span: TimeSpan): void => {
  const preset = screen
    .getAllByRole("button", { name: label(span) })
    .find((b) => b.hasAttribute("aria-pressed"));
  assertDefined(preset);
  fireEvent.click(preset);
};

// Creates a range that starts the given hours before the end of time, so only a planned
// range sorts ahead of it in the newest-first list. It leads the lists of other specs
// too, so it is deleted once the test finishes.
const createLeadingRange = async (hours: number): Promise<ranger.Range> => {
  const start = TimeStamp.MAX.sub(TimeSpan.hours(hours));
  return await createTestRange(client, {
    timeRange: start.spanRange(TimeSpan.hours(1)),
  });
};

// Reads the option texts once they show every given range. The ranges of other specs
// can move the list only before the read.
const optionsShowing = async (...ranges: ranger.Range[]): Promise<string[]> =>
  await waitFor(() => {
    const texts = screen.getAllByRole("option").map((o) => o.textContent ?? "");
    for (const { name } of ranges)
      expect(texts.some((t) => t.includes(name))).toBe(true);
    return texts;
  });

const expectRanges = async (key: string, ranges: ranger.Ref[]): Promise<void> =>
  await waitFor(async () =>
    expect((await reader.linePlots.retrieve(key)).ranges).toEqual(
      ranges.map((r) => expect.objectContaining(r)),
    ),
  );

const local = (hour: number): TimeStamp =>
  new TimeStamp(new Date(2026, 7, 23, hour, 0));

const fixed = (startHour: number, endHour: number): ranger.Ref => ({
  variant: "window",
  window: staticWindow(new TimeRange(local(startHour), local(endHour))),
});

const FIVE_MIN = TimeSpan.minutes(5);
const FORTY_FIVE_MIN = TimeSpan.minutes(45);

describe("lineplot/toolbar/Data", () => {
  describe("time mode", () => {
    const expectTimeMode = async (key: string, mode: lineplot.TimeMode) =>
      await waitFor(async () =>
        expect((await reader.linePlots.retrieve(key)).axes.x1.kind).toEqual({
          type: "time",
          mode,
        }),
      );

    it("saves relative time on the x axis, then absolute time", async () => {
      const { key } = await renderData([fixed(9, 10)]);
      fireEvent.click(screen.getByText("Relative"));
      await expectTimeMode(key, "relative");
      fireEvent.click(screen.getByText("Absolute"));
      await expectTimeMode(key, "absolute");
    });

    it("offers relative time once a range has a zero", async () => {
      await renderData([rolling(FIVE_MIN), fixed(9, 10)]);
      expect(screen.getByText("Relative")).toBeDefined();
    });

    it("does not offer relative time when no range has a zero", async () => {
      await renderData([rolling(FIVE_MIN), rolling(FORTY_FIVE_MIN)]);
      expect(screen.queryByText("Relative")).toBeNull();
    });

    it("keeps offering relative time while the x axis is in relative time", async () => {
      await renderLinePlot(Toolbar, {
        linePlot: {
          ranges: [rolling(FIVE_MIN)],
          axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
        },
      });
      await screen.findByText("Ranges");
      expect(screen.getByText("Relative")).toBeDefined();
    });

    it("does not offer relative time on an x axis that does not show time", async () => {
      const x = await client.channels.create({
        name: uniqueName("plot_x"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await renderLinePlot(Toolbar, {
        linePlot: {
          channels: { x1: x.key },
          axes: { x1: { key: "x1", kind: { type: "value" } } },
        },
      });
      await screen.findByText("Ranges");
      expect(screen.queryByText("Relative")).toBeNull();
    });
  });

  describe("rolling window", () => {
    it("names the dialog and the list of ranges", async () => {
      await renderData();
      openSearch();
      const name = "Options for Ranges";
      expect(screen.getByRole("dialog", { name })).toBeTruthy();
      expect(screen.getByRole("listbox", { name })).toBeTruthy();
    });

    it("lists the presets as a row, apart from the ranges", async () => {
      await renderData([]);
      openSearch();
      expect(screen.getByRole("button", { name: label(FIVE_MIN) })).toBeDefined();
      const ranges = within(screen.getByRole("listbox"));
      expect(ranges.queryByText(label(FIVE_MIN))).toBeNull();
    });

    it("keeps one window, replacing it with the next preset picked", async () => {
      const { key } = await renderData([]);
      openSearch();
      clickPreset(FIVE_MIN);
      await expectRanges(key, [rolling(FIVE_MIN)]);
      clickPreset(TimeSpan.hours(1));
      await expectRanges(key, [rolling(TimeSpan.hours(1))]);
    });

    it("keeps the other ranges when the window changes", async () => {
      const created = await createTestRange(client);
      const persisted: ranger.Ref = { variant: "key", key: created.key };
      const { key } = await renderData([persisted, rolling(FIVE_MIN)]);
      openSearch();
      clickPreset(TimeSpan.hours(1));
      await expectRanges(key, [persisted, rolling(TimeSpan.hours(1))]);
    });

    it("clears the window when its preset is clicked again", async () => {
      const { key } = await renderData([rolling(FIVE_MIN)]);
      openSearch();
      clickPreset(FIVE_MIN);
      await expectRanges(key, []);
    });

    it("clears the window with the Off option", async () => {
      const { key } = await renderData([rolling(FIVE_MIN)]);
      openSearch();
      fireEvent.click(screen.getByRole("button", { name: "Off" }));
      await expectRanges(key, []);
    });

    it("marks Off while the plot has no window", async () => {
      await renderData([]);
      openSearch();
      const off = screen.getByRole("button", { name: "Off" });
      expect(off.getAttribute("aria-pressed")).toBe("true");
    });

    it("sets the window to a duration typed into the search on Enter", async () => {
      const { key } = await renderData([rolling(FIVE_MIN)]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: "45m" } });
      fireEvent.keyDown(input, { key: "Enter" });
      await expectRanges(key, [rolling(FORTY_FIVE_MIN)]);
      expect(screen.queryByPlaceholderText(SEARCH_PLACEHOLDER)).toBeNull();
    });

    it("keeps Enter on a typed duration from selecting a range", async () => {
      const range = await createTestRange(client, {
        name: uniqueName("45m burn"),
        timeRange: new TimeRange(1_000_000_000, 3_000_000_000),
      });
      const { key } = await renderData([rolling(FIVE_MIN)]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: "45m" } });
      await screen.findByText(range.name);
      act(() => {
        fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
      });
      await expectRanges(key, [rolling(FORTY_FIVE_MIN)]);
    });

    it("picks the range of the text on an Enter before it arrives", async () => {
      const [first, second] = await Promise.all(
        ["first", "second"].map(
          async (name) =>
            await createTestRange(client, { name: `${name}${uniqueToken()}` }),
        ),
      );
      const { key } = await renderData([]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: first.name } });
      await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(1));
      const held = holdRequests(client, "/range/retrieve");
      fireEvent.change(input, { target: { value: second.name } });
      await waitFor(() => expect(held.sent()).toBeGreaterThan(0));
      fireEvent.keyDown(input, { key: "Enter" });
      expect(screen.getByRole("option", { name: new RegExp(first.name) })).toBeTruthy();
      held.release();
      await expectRanges(key, [{ variant: "key", key: second.key }]);
    });

    it("picks nothing for a failed search, and the range of the next text", async () => {
      const { name, key: range } = await createTestRange(client, {
        name: `range${uniqueToken()}`,
      });
      const { key } = await renderData([]);
      const input = openSearch();
      let fails = true;
      failRequests(
        client,
        (target) => fails && target === "/range/retrieve",
        new Error("no answer"),
      );
      const enter = (value: string): void => {
        fireEvent.change(input, { target: { value } });
        fireEvent.keyDown(input, { key: "Enter" });
        fireEvent.keyUp(input, { key: "Enter" });
      };
      enter(`failing${uniqueToken()}`);
      await screen.findByText("No answer");
      await expectRanges(key, []);
      fails = false;
      enter(name);
      await expectRanges(key, [{ variant: "key", key: range }]);
    });

    it("lists a live option for a duration typed into the search", async () => {
      await renderData([]);
      search("45m");
      const [first] = screen.getAllByRole("option");
      expect(first).toBe(liveOption());
      expect(within(first).getByText(label(FORTY_FIVE_MIN))).toBeDefined();
      expect(screen.queryByText("No ranges found")).toBeNull();
    });

    it("lists a live option for a span after last or past", async () => {
      await renderData([]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: "last 2 hours" } });
      expect(within(liveOption()).getByText(label(TimeSpan.hours(2)))).toBeDefined();
      fireEvent.change(input, { target: { value: "the past hour" } });
      expect(within(liveOption()).getByText(label(TimeSpan.HOUR))).toBeDefined();
      fireEvent.change(input, { target: { value: "last min" } });
      expect(within(liveOption()).getByText(label(TimeSpan.MINUTE))).toBeDefined();
    });

    it.each([
      "previous hour",
      "this past hour",
      "in the last hour",
      "within the past hour",
    ])("lists a live option for %s", async (term) => {
      await renderData([]);
      search(term);
      expect(within(liveOption()).getByText(label(TimeSpan.HOUR))).toBeDefined();
    });

    it("says no ranges match a search that finds none", async () => {
      await renderData([]);
      search(uniqueToken());
      await screen.findByText("No ranges found");
    });

    it("replaces the window with the live option picked", async () => {
      const { key } = await renderData([fixed(1, 2), rolling(FIVE_MIN)]);
      search("45m");
      fireEvent.click(liveOption());
      await expectRanges(key, [fixed(1, 2), rolling(FORTY_FIVE_MIN)]);
    });

    it("clears the window when its live option is picked again", async () => {
      const { key } = await renderData([rolling(FIVE_MIN)]);
      search("5m");
      fireEvent.click(liveOption());
      await expectRanges(key, []);
    });

    it("marks the live option selected while its window is live", async () => {
      await renderData([rolling(FIVE_MIN)]);
      search("5m");
      expect(liveOption().getAttribute("aria-selected")).toBe("true");
    });

    it("takes no window on Enter when the search is not a duration", async () => {
      const { key } = await renderData([rolling(FIVE_MIN)]);
      const input = openSearch();
      for (const value of ["0s", "banana"]) {
        fireEvent.change(input, { target: { value } });
        fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
      }
      expect(
        await screen.findByText(label(FIVE_MIN), { selector: "span" }),
      ).toBeDefined();
      expect(screen.getByPlaceholderText(SEARCH_PLACEHOLDER)).toBe(input);
      // Enter still clicks the first range the list shows, and the ranges of other
      // specs can lead it, so only the windows are read.
      const { ranges } = await reader.linePlots.retrieve(key);
      expect(ranges.filter(({ variant }) => variant === "window")).toEqual([
        expect.objectContaining(rolling(FIVE_MIN)),
      ]);
    });

    it("keeps the presets out of the search list's keys", async () => {
      await renderData([]);
      search("banana");
      act(() => {
        fireEvent.keyDown(window, { key: "ArrowDown", code: "ArrowDown" });
        fireEvent.keyDown(window, { key: "Enter", code: "Enter" });
      });
      const pressed = within(screen.getByRole("dialog"))
        .getAllByRole("button")
        .filter((b) => b.getAttribute("aria-pressed") === "true")
        .map((b) => b.textContent);
      expect(pressed).toEqual(["Off"]);
    });

    it("clears the window when its tag is closed", async () => {
      const { key } = await renderData([rolling(FORTY_FIVE_MIN)]);
      await screen.findByText(label(FORTY_FIVE_MIN));
      fireEvent.click(findTagCloseButton(label(FORTY_FIVE_MIN)));
      await expectRanges(key, []);
    });
  });

  describe("ranges", () => {
    it("cuts the name of a range, never its time, in a narrow picker", async () => {
      const start = new TimeStamp(new Date(2020, 11, 30, 18));
      const range = await createTestRange(client, {
        name: uniqueName("soak_of_the_oxidizer_tank_before_the_long_burn"),
        timeRange: new TimeRange(start, start.add(TimeSpan.days(2))),
      });
      const { innerWidth, innerHeight } = window;
      onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
      await page.viewport(440, 800);
      await renderData([rolling(FIVE_MIN)]);
      search(range.name);
      const time = await screen.findByText(/^Dec 30, 2020 18:00:00/);
      const option = time.closest<HTMLElement>("[role=option]");
      assertDefined(option);
      // The name fades out the part that does not fit.
      const name = within(option).getByText(range.name);
      const box = time.getBoundingClientRect();
      expect(name.clientWidth).toBeGreaterThan(0);
      expect(name.clientWidth).toBeLessThan(name.scrollWidth);
      expect(name.getBoundingClientRect().right).toBeLessThan(box.left);
      expect(box.right).toBeLessThan(option.getBoundingClientRect().right);
      const line = parseFloat(getComputedStyle(time).lineHeight);
      expect(box.height).toBeLessThan(line * 1.5);
    });

    it("adds a range that no one starred as a key reference", async () => {
      const created = await createTestRange(client);
      const { key } = await renderData([]);
      search(created.name);
      // Before the search answers, the ranges of other specs can move the option out of
      // the list. The spec clicks it once the list holds only the answer.
      const option = await waitFor(() => {
        const [only, ...rest] = screen.getAllByRole("option");
        expect(rest).toHaveLength(0);
        expect(only.textContent).toContain(created.name);
        return only;
      });
      fireEvent.click(option);
      await expectRanges(key, [{ variant: "key", key: created.key }]);
    });

    it("adds a range dropped on the ranges trigger as a key reference", async () => {
      const created = await createTestRange(client);
      const RangeSource = (): ReactElement => {
        const { startDrag } = Haul.useDrag({ type: "test-source" });
        return createElement("button", {
          "aria-label": "Drag range",
          onDragStart: (event: DragEvent) =>
            startDrag({
              event,
              items: [Ranger.createHaulItem(created.payload)],
              preview: null,
            }),
        });
      };
      const WithSource = (): ReactElement =>
        createElement(
          Haul.Provider,
          null,
          createElement(RangeSource),
          createElement(Toolbar),
        );
      const { key } = await renderLinePlot(WithSource, { linePlot: { ranges: [] } });
      const drag = { dataTransfer: new DataTransfer() };
      fireEvent.dragStart(
        await screen.findByRole("button", { name: "Drag range" }),
        drag,
      );
      fireEvent.drop(screen.getByRole("button", { name: "Ranges" }), drag);
      await expectRanges(key, [{ variant: "key", key: created.key }]);
    });

    it("lists the ranges newest first", async () => {
      // The picker lists the ranges of other specs too, so the spec checks its rows
      // against the Core's own newest-first answer. Its own two ranges make sure there
      // are at least two rows.
      await createTestRange(client);
      await createTestRange(client);
      await renderData([]);
      openSearch();
      await waitFor(async () => {
        const keys = screen.getAllByRole("option").map((o) => o.id);
        expect(keys.length).toBeGreaterThanOrEqual(2);
        const listed = await reader.ranges.retrieve({ where: { key: { in: keys } } });
        const newest = await reader.ranges.retrieve({
          order: { field: "time_range_start", descending: true },
          limit: keys.length,
        });
        // Ranges with one start can come in any order, so the spec compares starts.
        const startOf = (key: string) =>
          listed.find((r) => r.key === key)?.timeRange.start.valueOf();
        expect(keys.map(startOf)).toEqual(
          newest.map((r) => r.timeRange.start.valueOf()),
        );
      });
    });

    it("lists the plotted ranges first", async () => {
      const plotted = await createTestRange(client);
      // It sorts ahead of the plotted range, which leads only because it is plotted.
      const newer = await createLeadingRange(2);
      await renderData([{ variant: "key", key: plotted.key }]);
      // The tag reads the range, so the picker can put it first when it opens.
      await screen.findByText(plotted.name);
      openSearch();
      const [first] = await optionsShowing(plotted, newer);
      expect(first).toContain(plotted.name);
    });

    it("watches no plotted window when it opens", async () => {
      const plotted = await createTestRange(client);
      await renderData([
        rolling(FIVE_MIN),
        fixed(9, 10),
        { variant: "key", key: plotted.key },
      ]);
      await screen.findByText(plotted.name);
      // A read of the cache also calls watch, so only the keys that subscribe count.
      const watch = client.ranges.watch.bind(client.ranges);
      const subscribed: string[] = [];
      const spy = vi.spyOn(client.ranges, "watch").mockImplementation((query) => {
        const live = watch(query);
        // The list query keeps its identity, or the list reads again on each render.
        if (typeof query !== "string") return live;
        return {
          ...live,
          onChange: (handler) => {
            subscribed.push(query);
            return live.onChange(handler);
          },
        };
      });
      onTestFinished(() => spy.mockRestore());
      openSearch();
      await optionsShowing(plotted);
      // The Core reads a watched key that is not a UUID as a range name.
      const names = subscribed.filter((query) => !ranger.keyZ.safeParse(query).success);
      expect(names).toEqual([]);
    });

    it("marks each key reference's tag with the stage of its range", async () => {
      const now = TimeStamp.now();
      const create = async (start: TimeSpan, end: TimeSpan): Promise<ranger.Ref> => {
        const { key } = await createTestRange(client, {
          name: uniqueName("range"),
          timeRange: new TimeRange(now.add(start), now.add(end)),
        });
        return { variant: "key", key };
      };
      await renderData([
        await create(TimeSpan.hours(-2), TimeSpan.hours(-1)),
        await create(TimeSpan.hours(-1), TimeSpan.hours(1)),
        await create(TimeSpan.hours(1), TimeSpan.hours(2)),
      ]);
      // Each tag reads its range on its own, so each icon arrives on its own.
      expect(await screen.findByLabelText("Completed")).toBeDefined();
      expect(await screen.findByLabelText("In progress")).toBeDefined();
      expect(await screen.findByLabelText("To do")).toBeDefined();
    });

    it("names a key reference's tag after the Core range", async () => {
      const created = await createTestRange(client);
      await renderData([{ variant: "key", key: created.key }]);
      expect(await screen.findByText(created.name)).toBeDefined();
    });
  });

  describe("channel menu", () => {
    it("downloads a chosen channel on the time of the plot", async () => {
      const data = await newStoredChannel(client);
      await renderLinePlot(withChannelMenu(Toolbar), {
        linePlot: {
          channels: { y1: [data.key] },
          ranges: [fixed(9, 10), fixed(11, 12)],
        },
      });
      await screen.findByText(data.name);
      await openContextMenu(data.name);
      fireEvent.click(await screen.findByText("Download data"));
      const dialog = await findDownloadDialog();
      expect(await within(dialog).findByText("2 times")).toBeDefined();
      // The dialog reads the real clock, and adds the year when it is not this one.
      expect(dialog.textContent).toMatch(
        /Aug 23(, 2026)? 09:00:00.*Aug 23(, 2026)? .*12:00:00/,
      );
      expect(await within(dialog).findByText("1 selected")).toBeDefined();
    });
  });

  describe("range menu", () => {
    const expectNoMenu = async (el: HTMLElement): Promise<void> => {
      fireEvent.contextMenu(el);
      await act(async () => {});
      expect(screen.queryByRole("menu")).toBeNull();
    };

    // The menu key acts on the lit option, which the list lights after a search.
    const pressMenuKeyOn = async (name: string | RegExp): Promise<void> => {
      await waitFor(() =>
        expect(screen.getByRole("option", { name }).className).toContain(
          "lyra--hovered",
        ),
      );
      fireEvent.keyDown(screen.getByPlaceholderText(SEARCH_PLACEHOLDER), {
        key: "F10",
        code: "F10",
        shiftKey: true,
      });
    };

    it("opens on a chosen range, and downloads it with the plot's channels", async () => {
      const data = await newStoredChannel(client);
      const created = await createTestRange(client);
      await renderLinePlot(Toolbar, {
        linePlot: {
          channels: { y1: [data.key] },
          ranges: [{ variant: "key", key: created.key }],
        },
      });
      await screen.findByText(created.name);
      await openContextMenu(created.name);
      expect(await screen.findByRole("menuitem", { name: "Labels" })).toBeDefined();
      fireEvent.click(await screen.findByText("Download data"));
      const dialog = await findDownloadDialog();
      expect(
        await within(dialog).findByRole("button", { name: `Range ${created.name}` }),
      ).toBeDefined();
      fireEvent.click(await within(dialog).findByText("Show selected"));
      expect(await within(dialog).findByText(data.name)).toBeDefined();
    });

    it("opens on a range in the list, and closes the list once an item acts", async () => {
      const listed = await createLeadingRange(1);
      await renderData([]);
      openSearch();
      await optionsShowing(listed);
      await openContextMenu(listed.name);
      const item = await screen.findByRole("menuitem", { name: "Favorite" });
      expect(screen.getByRole("listbox")).toBeDefined();
      fireEvent.click(item);
      expect(screen.queryByRole("listbox")).toBeNull();
    });

    const expectRename = async (range: ranger.Range): Promise<void> => {
      await openContextMenu(range.name);
      fireEvent.click(await screen.findByText("Rename"));
      const field = await awaitTextEditingElement();
      expect(field.textContent).toEqual(range.name);
      const name = uniqueName("renamed");
      commitTextEdit(field, name);
      await waitFor(async () =>
        expect((await reader.ranges.retrieve(range.key)).name).toEqual(name),
      );
      await awaitTextEditingExit();
      expect(await screen.findByText(name)).toBeDefined();
    };

    it("renames a chosen range in its tag", async () => {
      const chosen = await createTestRange(client);
      await renderData([{ variant: "key", key: chosen.key }]);
      await screen.findByText(chosen.name);
      await expectRename(chosen);
      expect(screen.queryByRole("listbox")).toBeNull();
    });

    it("renames a range in the list, and keeps the list open", async () => {
      const listed = await createLeadingRange(1);
      await renderData([]);
      openSearch();
      await optionsShowing(listed);
      await expectRename(listed);
      expect(screen.getByRole("listbox")).toBeDefined();
    });

    it("opens on the lit range of the list on Shift+F10", async () => {
      const listed = await createTestRange(client);
      await renderData([]);
      search(listed.name);
      await pressMenuKeyOn(new RegExp(listed.name));
      fireEvent.click(await screen.findByText("Download data"));
      const dialog = await findDownloadDialog();
      expect(
        await within(dialog).findByRole("button", { name: `Range ${listed.name}` }),
      ).toBeDefined();
    });

    it("does not open on a window, chosen or typed", async () => {
      await renderData([rolling(FIVE_MIN), fixed(9, 10)]);
      await expectNoMenu(screen.getByText(label(FIVE_MIN)));
      await expectNoMenu(screen.getByText(/09:00 → 10:00/));
      search("45m");
      await expectNoMenu(liveOption());
      await pressMenuKeyOn(/Live window/);
      expect(screen.queryByRole("menu")).toBeNull();
    });

    it("does not open on a range the Core deleted", async () => {
      const created = await createTestRange(client);
      await client.ranges.delete(created.key);
      await renderData([{ variant: "key", key: created.key }]);
      await expectNoMenu(await screen.findByText("Deleted range"));
    });
  });

  it("marks a range the Core deleted and removes it when its tag is closed", async () => {
    const created = await createTestRange(client);
    await client.ranges.delete(created.key);
    const { key } = await renderData([{ variant: "key", key: created.key }]);
    await screen.findByText("Deleted range");
    fireEvent.click(findTagCloseButton("Deleted range"));
    await expectRanges(key, []);
  });

  describe("typed time range", () => {
    const YESTERDAY_ONE_TO_TWO = "Yesterday from 1pm to 2pm";

    const fixedOption = (): Promise<HTMLElement> =>
      screen.findByRole("option", { name: /Fixed window/ });

    it("lists a fixed option labeled with the times it reads", async () => {
      await renderAtNow([]);
      search(YESTERDAY_ONE_TO_TWO);
      const option = await fixedOption();
      expect(within(option).getByText("Yesterday 13:00 → 14:00")).toBeDefined();
      expect(screen.getAllByRole("option")[0]).toBe(option);
    });

    it("adds the fixed window beside the live one on Enter", async () => {
      const { key } = await renderAtNow([rolling(FIVE_MIN)]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: YESTERDAY_ONE_TO_TWO } });
      await fixedOption();
      fireEvent.keyDown(input, { key: "Enter" });
      const start = new TimeStamp(new Date(2026, 10, 2, 13, 0));
      await expectRanges(key, [
        rolling(FIVE_MIN),
        {
          variant: "window",
          window: staticWindow(new TimeRange(start, start.add(TimeSpan.HOUR))),
        },
      ]);
      expect(screen.queryByPlaceholderText(SEARCH_PLACEHOLDER)).toBeNull();
    });

    it("adds the fixed window picked from the list", async () => {
      const { key } = await renderAtNow([]);
      search(YESTERDAY_ONE_TO_TWO);
      fireEvent.click(await fixedOption());
      const start = new TimeStamp(new Date(2026, 10, 2, 13, 0));
      await expectRanges(key, [
        {
          variant: "window",
          window: staticWindow(new TimeRange(start, start.add(TimeSpan.HOUR))),
        },
      ]);
    });

    it("adds the hovered range on Enter instead of the fixed window", async () => {
      const range = await createTestRange(client, {
        name: uniqueName(YESTERDAY_ONE_TO_TWO),
        timeRange: new TimeRange(1_000_000_000, 3_000_000_000),
      });
      // The unsearched list shows this newer range above the hovered one, and the
      // search leaves it out, so the options are these two only once the search lands.
      await createTestRange(client);
      const { key } = await renderAtNow([]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: YESTERDAY_ONE_TO_TWO } });
      const rangeOption = await waitFor(() => {
        const options = screen.getAllByRole("option");
        expect(options.map((o) => o.textContent)).toEqual([
          expect.stringContaining("Fixed window"),
          expect.stringContaining(range.name),
        ]);
        return options[1];
      });
      fireEvent.pointerMove(rangeOption, { pointerType: "mouse", clientX: 1 });
      fireEvent.pointerMove(rangeOption, { pointerType: "mouse", clientX: 2 });
      act(() => {
        fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
      });
      await expectRanges(key, [{ variant: "key", key: range.key }]);
    });

    it("lists the clock hour for this hour", async () => {
      await renderAtNow([]);
      search("this hour");
      const option = await fixedOption();
      expect(within(option).getByText("15:00 → 16:00")).toBeDefined();
    });

    it("keeps last week a fixed calendar week", async () => {
      await renderAtNow([]);
      search("last week");
      await fixedOption();
      expect(screen.queryByRole("option", { name: /Live window/ })).toBeNull();
    });

    it("lists no fixed option when other words name a range", async () => {
      await renderAtNow([]);
      const input = openSearch();
      fireEvent.change(input, { target: { value: YESTERDAY_ONE_TO_TWO } });
      await fixedOption();
      fireEvent.change(input, { target: { value: `monday ${uniqueToken()}` } });
      await screen.findByText("No ranges found");
      expect(screen.queryByRole("option", { name: /Fixed window/ })).toBeNull();
    });
  });

  describe("static window", () => {
    it("marks each tag with the stage of its window", async () => {
      const now = TimeStamp.now();
      const window = (start: TimeSpan, end: TimeSpan): ranger.Ref => ({
        variant: "window",
        window: staticWindow(new TimeRange(now.add(start), now.add(end))),
      });
      await renderData([
        window(TimeSpan.hours(-2), TimeSpan.hours(-1)),
        window(TimeSpan.hours(-1), TimeSpan.hours(1)),
        window(TimeSpan.hours(1), TimeSpan.hours(2)),
      ]);
      expect(await screen.findByLabelText("Completed")).toBeDefined();
      expect(screen.getByLabelText("In progress")).toBeDefined();
      expect(screen.getByLabelText("To do")).toBeDefined();
    });

    describe("label", () => {
      it("labels its tag with the times, read-only", async () => {
        await renderAtNow([fixed(14, 16)]);
        expect(await screen.findByText("Aug 23 14:00 → 16:00")).toBeDefined();
        expect(screen.queryByLabelText("Start")).toBeNull();
      });

      it("shows seconds and no day for a short window today", async () => {
        const start = new TimeStamp(new Date(2026, 10, 3, 12, 0, 5));
        await renderAtNow([
          {
            variant: "window",
            window: staticWindow(new TimeRange(start, start.add(TimeSpan.seconds(30)))),
          },
        ]);
        expect(await screen.findByText("12:00:05 → 12:00:35")).toBeDefined();
      });

      it("shows the end's day when the window crosses midnight", async () => {
        await renderAtNow([
          {
            variant: "window",
            window: staticWindow(
              new TimeRange(local(22), new TimeStamp(new Date(2026, 7, 24, 2, 0))),
            ),
          },
        ]);
        expect(await screen.findByText("Aug 23 22:00 → Aug 24 02:00")).toBeDefined();
      });
    });
  });

  it("removes a static window when its tag is closed", async () => {
    const { key } = await renderData([
      {
        variant: "window",
        window: staticWindow(new TimeRange(1_000_000_000, 2_000_000_000)),
      },
    ]);
    fireEvent.click(await screen.findByRole("button", { name: /^Remove / }));
    await expectRanges(key, []);
  });

  it("clears the X channel with the clear button on its icon", async () => {
    const x = await newStoredChannel(client, DataType.TIMESTAMP);
    const { key } = await renderLinePlot(Toolbar, {
      linePlot: { channels: { x1: x.key } },
    });
    fireEvent.click(await screen.findByLabelText(`Clear ${x.name}`));
    await waitFor(async () => {
      const plot = await reader.linePlots.retrieve(key);
      expect(plot.channels.x1).toBeUndefined();
    });
    expect(screen.queryByLabelText(`Clear ${x.name}`)).toBeNull();
  });

  it("shows an empty X channel as time with an auto chip", async () => {
    await renderData();
    const item = getInputItem("X1");
    expect(within(item).getByText("Time")).toBeDefined();
    expect(within(item).getByText("Auto")).toBeDefined();
  });

  it("leaves the bytes channels out of the Y axis channel list", async () => {
    const prefix = uniqueName("plottable");
    const [numeric, bytes] = await client.channels.create([
      { name: `${prefix}_numeric`, dataType: DataType.FLOAT32 },
      { name: `${prefix}_bytes`, dataType: DataType.BYTES },
    ]);
    await renderData();
    fireEvent.click(within(getInputItem("Y1")).getByRole("button"));
    fireEvent.change(await screen.findByPlaceholderText("Search channels..."), {
      target: { value: prefix },
    });
    // The Core sends both channels in one result, so the list is complete here.
    expect(await screen.findByText(numeric.name)).toBeDefined();
    expect(screen.queryByText(bytes.name)).toBeNull();
  });

  it("plots against the values of a channel picked for X", async () => {
    const prefix = uniqueName("x_pick");
    const [data] = await client.channels.create([
      {
        name: `${prefix}_data`,
        dataType: DataType.FLOAT32,
      },
    ]);
    const { key } = await renderData();
    fireEvent.click(within(getInputItem("X1")).getByRole("button"));
    await pickOption(data.name, "Search channels...");
    await waitFor(async () => {
      const plot = await reader.linePlots.retrieve(key);
      expect(plot.channels.x1).toBe(data.key);
      expect(plot.axes.x1.kind).toEqual({ type: "value" });
    });
  });

  it("returns the X channel to time with the pinned time option", async () => {
    const x = await newStoredChannel(client, DataType.TIMESTAMP);
    const { key } = await renderLinePlot(Toolbar, {
      linePlot: { channels: { x1: x.key } },
    });
    fireEvent.click(await findDialogTriggerByText(x.name));
    fireEvent.click(
      await screen.findByText(
        "Automatically uses each channel's time. Best for most needs.",
      ),
    );
    await waitFor(async () => {
      const plot = await reader.linePlots.retrieve(key);
      expect(plot.channels.x1).toBeUndefined();
    });
  });
});

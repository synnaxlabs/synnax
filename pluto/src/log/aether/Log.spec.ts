// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, log as clientLog } from "@synnaxlabs/client";
import { SyntheticCore } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, sleep, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { log, type LogEntry, StreamMultiChannelLog } from "@/log/aether";
import { logTest } from "@/log/aether/testutil";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const REGION_500 = box.construct({ x: 0, y: 0 }, { width: 400, height: 500 });

const makeEntry = (i: number, channelKey: number = 1): LogEntry => ({
  channelKey,
  timestamp: TimeStamp.milliseconds(i * 1000),
  value: String(i),
});

const SCROLLBAR_WIDTH = 6;

// The thumb is the only rounded rect drawn at the scrollbar width; selection bands are
// unrounded and span the full region.
const findThumb = (recorder: ReturnType<typeof canvasTest.record>) => {
  const call = recorder.lower2d.calls.findLast(
    ({ op, args }) => op === "roundRect" && args[2] === SCROLLBAR_WIDTH,
  );
  if (call == null) return null;
  const [x, y, width, height] = call.args as number[];
  return { x, y, width, height };
};

const selectedText = (leaf: log.Log): string =>
  leaf
    .selection()
    .lines.map(({ text }) => text)
    .join("\n");

let testIdCounter = 0;

const baseInput = (
  testId: string,
  region: box.Box,
  overrides: Record<string, unknown>,
): Record<string, unknown> => ({
  region,
  wheelPos: 0,
  scrolling: false,
  empty: true,
  visible: true,
  telem: logTest.mockSourceSpec(testId),
  ...overrides,
});

// Mounts a Log under the real provider stack. The mock source is registered before
// mount so the telem TestFactory resolves it on the first afterUpdate; a second update
// runs after pushing entries so the Log reads them.
const setup = (
  entries: LogEntry[] = [],
  region: box.Box = REGION_500,
  stateOverrides: Record<string, unknown> = {},
  theme: theme.Theme = THEME,
) => {
  const testId = `log-test-${++testIdCounter}`;
  const source = new logTest.MockSource();
  logTest.registerMockSource(testId, source);
  const recorder = canvasTest.record();
  const input = baseInput(testId, region, stateOverrides);
  const h = renderAether(log.Log, {
    state: log.logStateZ.parse(input),
    theming: { theme, fontURLs: [] },
    render: recorder,
  });
  source.push(...entries);
  h.setState(() => log.logStateZ.parse(input));
  return {
    h,
    leaf: h.component,
    source,
    recorder,
    updateState: (overrides: Record<string, unknown>) =>
      h.setState(() => log.logStateZ.parse(baseInput(testId, region, overrides))),
  };
};

describe("log/aether/Log", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  describe("lineHeight", () => {
    it("should calculate from theme typography and base size", () => {
      const { leaf } = setup();
      const expected = THEME.typography[leaf.state.font].size * THEME.sizes.base;
      expect(leaf.lineHeight).toBe(expected);
      expect(leaf.lineHeight).toBeGreaterThan(0);
    });
  });

  describe("code font measures", () => {
    const metrics = (ascent: number, descent: number): TextMetrics => ({
      width: 24,
      actualBoundingBoxAscent: ascent,
      actualBoundingBoxDescent: descent,
      actualBoundingBoxLeft: 0,
      actualBoundingBoxRight: 24,
      fontBoundingBoxAscent: 10,
      fontBoundingBoxDescent: 2,
      emHeightAscent: 10,
      emHeightDescent: 2,
      alphabeticBaseline: 0,
      hangingBaseline: 8,
      ideographicBaseline: -2,
    });

    // Remeasures the Log with metrics, then renders it with its first entry selected.
    const measure = (m: TextMetrics) => {
      const overrides = { selectionStart: 0, selectionEnd: 0 };
      const s = setup([makeEntry(0)], REGION_500, overrides);
      vi.spyOn(s.recorder.text, "metrics").mockReturnValue(m);
      s.updateState(overrides);
      s.recorder.clear();
      s.leaf.render();
      return s;
    };

    const selectionY = (recorder: ReturnType<typeof canvasTest.record>): number => {
      const band = recorder.lower2d.calls.find(
        ({ op, args }) => op === "rect" && args[2] === box.width(REGION_500),
      );
      assert(band != null);
      return Number(band.args[1]);
    };

    it("should place the value one character width per prefix character", () => {
      const { recorder } = measure(metrics(8, 2));
      const [prefix, value] = recorder.lower2d.calls.filter(
        ({ op }) => op === "fillText",
      );
      expect(Number(value.args[1]) - Number(prefix.args[1])).toEqual(
        String(prefix.args[0]).length * 24,
      );
    });

    it("should center the ink box within the row", () => {
      const { leaf, recorder } = measure(metrics(8, 2));
      // inkTop = fontAscent - actualAscent = 10 - 8 = 2
      // inkHeight = actualAscent + actualDescent = 8 + 2 = 10
      expect(selectionY(recorder)).toBeCloseTo(6 + 2 - (leaf.lineHeight - 10) / 2);
    });

    it("should offset by the ink top when the row exactly fits the ink", () => {
      const { leaf } = setup();
      const { recorder } = measure(metrics(leaf.lineHeight - 2, 2));
      expect(selectionY(recorder)).toBeCloseTo(6 + 12 - leaf.lineHeight);
    });

    it("should set the code font before measuring", () => {
      const { leaf, recorder, updateState } = setup();
      const fonts: string[] = [];
      vi.spyOn(recorder.text, "metrics").mockImplementation((_, font) => {
        fonts.push(font);
        return metrics(8, 2);
      });
      updateState({});
      expect(fonts).toContain(
        theme.fontString(THEME, { level: leaf.state.font, variant: "code" }),
      );
    });
  });

  describe("visibleLineCount", () => {
    it("should calculate how many lines fit in the region", () => {
      const entries = Array.from({ length: 50 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries);
      const regionHeight = box.height(REGION_500);
      const expected = Math.min(
        Math.floor((regionHeight - 12) / leaf.lineHeight),
        entries.length,
      );
      expect(leaf.visibleLineCount).toBe(expected);
    });

    it("should be capped at entry count when fewer entries than viewport", () => {
      const entries = [makeEntry(0)];
      const { leaf } = setup(entries);
      expect(leaf.visibleLineCount).toBe(1);
    });
  });

  describe("totalHeight", () => {
    it("should be entries.length * lineHeight", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries);
      expect(leaf.totalHeight).toBeCloseTo(entries.length * leaf.lineHeight);
    });
  });

  describe("empty state detection", () => {
    it("should set empty to false when entries arrive", () => {
      const entries = [makeEntry(0)];
      const { leaf } = setup(entries);
      expect(leaf.state.empty).toBe(false);
    });

    it("should keep empty true when no entries", () => {
      const { leaf } = setup([]);
      expect(leaf.state.empty).toBe(true);
    });

    it("should set empty to false while the source loads", () => {
      const { leaf, source } = setup([]);
      source.status = telem.LOADING_STATUS;
      source.notify();
      expect(leaf.state.empty).toBe(false);
    });

    it("should be blank only while loading with no entries", () => {
      const { leaf, source } = setup([]);
      source.status = telem.LOADING_STATUS;
      source.notify();
      expect(leaf.state.blank).toBe(true);
      source.push(makeEntry(0));
      source.notify();
      expect(leaf.state.blank).toBe(false);
      expect(leaf.state.loading).toBe(true);
    });

    it("should set loading while the source loads", () => {
      const { leaf, source } = setup([]);
      expect(leaf.state.loading).toBe(false);
      source.status = telem.LOADING_STATUS;
      source.notify();
      expect(leaf.state.loading).toBe(true);
      source.status = telem.SUCCESS_STATUS;
      source.notify();
      expect(leaf.state.loading).toBe(false);
    });

    it("should set loading while it holds entries", () => {
      const { leaf, source } = setup([makeEntry(0)]);
      source.status = telem.LOADING_STATUS;
      source.notify();
      expect(leaf.state.loading).toBe(true);
      expect(leaf.state.empty).toBe(false);
    });

    it("should not be empty while a filter has older samples to search", () => {
      const { leaf, source, updateState } = setup([]);
      updateState({ search: { text: "err", filtered: true } });
      expect(leaf.state.empty).toBe(false);
      source.exhausted = true;
      source.notify();
      expect(leaf.state.empty).toBe(true);
    });

    it("should set empty to true when the source loads no entries", () => {
      const { leaf, source } = setup([]);
      source.status = telem.LOADING_STATUS;
      source.notify();
      source.status = telem.SUCCESS_STATUS;
      source.notify();
      expect(leaf.state.empty).toBe(true);
    });
  });

  describe("scrollback", () => {
    it("should initialize scrollState with zero values", () => {
      const { leaf } = setup();
      expect(leaf.scrollState.offset).toBe(0);
      expect(leaf.scrollState.tail).toBe(0);
      expect(leaf.scrollState.scrollRef).toBe(0);
    });

    it("should enter scrollback when scrolling transitions from false to true", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });

      expect(leaf.scrollState.offset).toBe(entries.length);
      expect(leaf.scrollState.tail).toBe(0);
      expect(leaf.scrollState.scrollRef).toBe(100);
    });

    it("should not carry scrollback state into a later log", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      // A log mounted already paused runs the scrollback branch on its first update.
      setup(entries, REGION_500, { scrolling: true, empty: false });
      const { leaf } = setup(entries);
      expect(leaf.scrollState).toEqual({
        offset: 0,
        tail: 0,
        scrollRef: 0,
        moved: 0,
        awayFromEnd: false,
      });
    });

    it("should stay paused while new entries arrive after a pause at the newest entry", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false });
      source.push(...Array.from({ length: 20 }, (_, i) => makeEntry(100 + i)));
      updateState({ scrolling: true, empty: false });
      expect(leaf.state.scrolling).toBe(true);
      expect(leaf.scrollState.offset).toBe(100);
    });

    it("should stay paused when the pause begins at the newest entry", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false });
      updateState({ scrolling: true, empty: false });
      expect(leaf.state.scrolling).toBe(true);
    });

    it("should resume once the viewport returns to the newest entry", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      updateState({ scrolling: true, empty: false, wheelPos: 300 });
      expect(leaf.state.scrolling).toBe(true);
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      expect(leaf.state.scrolling).toBe(false);
    });

    it("should stay paused after a drag selects to the newest entry", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 300 });
      updateState({ scrolling: true, empty: false, wheelPos: 0, selecting: true });
      expect(leaf.state.scrolling).toBe(true);
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      expect(leaf.state.scrolling).toBe(true);
    });

    it("should resume the source when it resumes on its own", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      updateState({ scrolling: true, empty: false, wheelPos: 300 });
      expect(source.resumeCalls).toBe(0);
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      expect(source.resumeCalls).toBeGreaterThan(0);
    });

    it("should clear the loading state of a read that resuming cancels", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      updateState({ scrolling: true, empty: false, wheelPos: 300 });
      const { status } = source;
      source.status = { ...status, variant: "loading" };
      source.resume = () => {
        source.status = status;
      };
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      expect(leaf.state.loading).toBe(false);
    });

    it("should stamp resumedAt only when it resumes on its own", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      updateState({ scrolling: true, empty: false, wheelPos: 300 });
      expect(leaf.state.resumedAt).toBe(0);
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      expect(leaf.state.resumedAt).toBeGreaterThan(0);
    });
  });

  describe("newLines", () => {
    const pausedAfter = (streamedLines: number) => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const result = setup(entries);
      result.source.streamedLines = streamedLines;
      result.updateState({ scrolling: false, empty: false });
      result.updateState({ scrolling: true, empty: false });
      return result;
    };

    it("should count the lines that stream in while paused", () => {
      const { leaf, source } = pausedAfter(40);
      expect(leaf.state.newLines).toBe(0);
      source.streamedLines = 47;
      source.notify();
      expect(leaf.state.newLines).toBe(7);
    });

    it("should stay at zero while live", () => {
      const { leaf, source, updateState } = setup([makeEntry(0)]);
      updateState({ scrolling: false, empty: false });
      source.streamedLines = 5;
      source.notify();
      expect(leaf.state.newLines).toBe(0);
    });

    it("should clear the count on resume", () => {
      const { leaf, source, updateState } = pausedAfter(0);
      source.streamedLines = 3;
      source.notify();
      updateState({ scrolling: false, empty: false });
      expect(leaf.state.newLines).toBe(0);
    });

    it("should count from a source that replaces the one it paused on", () => {
      const { h } = pausedAfter(40);
      const testId = `log-test-${++testIdCounter}`;
      const replaced = new logTest.MockSource();
      logTest.registerMockSource(testId, replaced);
      h.setState(() =>
        log.logStateZ.parse(
          baseInput(testId, REGION_500, { scrolling: true, empty: false }),
        ),
      );
      replaced.streamedLines = 3;
      replaced.notify();
      expect(h.component.state.newLines).toBe(3);
    });

    it("should count from the next pause after a resume", () => {
      const { leaf, source, updateState } = pausedAfter(0);
      source.streamedLines = 3;
      source.notify();
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false });
      source.streamedLines = 5;
      source.notify();
      expect(leaf.state.newLines).toBe(2);
    });
  });

  describe("entries", () => {
    it("should store entries from telem source", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries);
      expect(leaf.entries).toHaveLength(5);
      expect(leaf.entries[0].value).toBe("0");
      expect(leaf.entries[4].value).toBe("4");
    });
  });

  describe("log.logStateZ schema", () => {
    it("should provide defaults for new selection fields", () => {
      const parsed = log.logStateZ.parse({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });
      expect(parsed.selectionStart).toBe(-1);
      expect(parsed.selectionEnd).toBe(-1);
    });

    it("should provide defaults for channel-related fields", () => {
      const parsed = log.logStateZ.parse({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });
      expect(parsed.channelNamesHidden).toBe(false);
      expect(parsed.timestampPrecision).toBe(0);
      expect(parsed.channelNames).toEqual({});
      expect(parsed.channels).toEqual([]);
    });

    it("should accept explicit channel config values", () => {
      const parsed = log.logStateZ.parse({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        channels: [
          clientLog.channelEntryZ.parse({
            channel: 1,
            color: { type: "fixed", value: "#ff0000" },
            precision: 3,
          }),
          clientLog.channelEntryZ.parse({ channel: 2 }),
        ],
        channelNamesHidden: true,
        timestampPrecision: 2,
      });
      expect(parsed.channelNamesHidden).toBe(true);
      expect(parsed.timestampPrecision).toBe(2);
      expect(parsed.channels).toHaveLength(2);
      expect(parsed.channels[0].color).toEqual({
        type: "fixed",
        value: [255, 0, 0, 255],
      });
      expect(parsed.channels[0].precision).toBe(3);
    });
  });

  describe("timestampPrecision", () => {
    const lineTime = (timestampPrecision: number, stamp = 1_123_456_789n): string => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: new TimeStamp(stamp), value: "v" },
      ];
      const { leaf } = setup(entries, REGION_500, {
        timestampPrecision,
        timeZone: "UTC",
        channelNamesHidden: true,
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      return selectedText(leaf).split(" ")[1];
    };

    it("should show whole seconds at a precision of 0", () => {
      expect(lineTime(0)).toBe("00:00:01");
    });

    it("should show milliseconds at a precision of 3", () => {
      expect(lineTime(3)).toBe("00:00:01.123");
    });

    it("should show microseconds at a precision of 6", () => {
      expect(lineTime(6)).toBe("00:00:01.123456");
    });

    it("should show nanoseconds at a precision of 9", () => {
      expect(lineTime(9)).toBe("00:00:01.123456789");
    });

    it("should show the fraction of a timestamp before 1970", () => {
      expect(lineTime(3, -1_123_456_789n)).toBe("23:59:58.876");
    });

    it("should pad leading zeros in the fraction", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: new TimeStamp(1_000_000_042n), value: "v" },
      ];
      const { leaf } = setup(entries, REGION_500, {
        timestampPrecision: 9,
        timeZone: "UTC",
        channelNamesHidden: true,
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).toMatch(/ 00:00:01\.000000042 /);
    });
  });

  describe("channel management", () => {
    it("should pass channel keys to telem source", () => {
      const { source } = setup([], REGION_500, {
        channels: [
          clientLog.channelEntryZ.parse({ channel: 1 }),
          clientLog.channelEntryZ.parse({ channel: 2 }),
          clientLog.channelEntryZ.parse({ channel: 3 }),
        ],
      });
      // afterUpdate calls setChannels on the source. Verify the filter works
      // by pushing entries for configured and unconfigured channels.
      source.push(makeEntry(0, 1), makeEntry(1, 2), makeEntry(2, 99));
      const keys = source.value().data.map((e) => e.channelKey);
      expect(keys).toContain(1);
      expect(keys).toContain(2);
      expect(keys).not.toContain(99);
    });

    // A search with its filter on, which reloads the entries of the source.
    const FILTERED = { text: "1", filtered: true };

    it("should return a paused view to its time when the filter changes", () => {
      const entries = Array.from({ length: 400 }, (_, i) => makeEntry(i, (i % 2) + 1));
      const { leaf, source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 2000, scrolling: true });
      const time = leaf.entries[leaf.scrollState.offset - 1].timestamp.valueOf();
      // The source reloads only its newest entries when the filter changes.
      source.setEntries(entries.slice(300));
      updateState({ ...base, wheelPos: 2000, scrolling: true, search: FILTERED });
      expect(source.loadOlderCalls).toBeGreaterThan(0);
      source.setEntries(entries);
      source.notify();
      const shown = leaf.entries.filter((e) => e.timestamp.valueOf() <= time);
      expect(leaf.scrollState.offset).toBe(shown.length);
    });

    it("should stay paused when the filter keeps no lines", () => {
      const entries = Array.from({ length: 400 }, (_, i) => makeEntry(i, (i % 2) + 1));
      const { leaf, source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 2000, scrolling: true });
      source.setEntries([]);
      const filtered = { ...base, wheelPos: 2000, scrolling: true, search: FILTERED };
      updateState(filtered);
      updateState(filtered);
      expect(leaf.state.scrolling).toBe(true);
      expect(source.resumeCalls).toBe(0);
    });

    it("should resume on a scroll down after a reload lands on the newest entry", () => {
      const entries = Array.from({ length: 400 }, (_, i) => makeEntry(i, (i % 2) + 1));
      const { leaf, source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 2000, scrolling: true });
      source.setEntries(entries.slice(394));
      source.exhausted = true;
      const filtered = { ...base, scrolling: true, search: FILTERED };
      updateState({ ...filtered, wheelPos: 2000 });
      updateState({ ...filtered, wheelPos: 2000 });
      updateState({ ...filtered, wheelPos: 1900 });
      expect(leaf.state.scrolling).toBe(false);
    });

    it("should stay paused when the kept entries fit on one screen", () => {
      const entries = Array.from({ length: 400 }, (_, i) => makeEntry(i, (i % 2) + 1));
      const { leaf, source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 2000, scrolling: true });
      source.setEntries(entries.slice(394));
      source.exhausted = true;
      const filtered = { ...base, wheelPos: 2000, scrolling: true, search: FILTERED };
      updateState(filtered);
      updateState(filtered);
      expect(leaf.state.scrolling).toBe(true);
      expect(source.resumeCalls).toBe(0);
    });
  });

  describe("search", () => {
    it("should filter the source by a search with its filter on", () => {
      const { source, updateState } = setup();
      updateState({ search: { text: "err", filtered: true } });
      expect(source.filter?.search).toEqual({ text: "err", mode: "text" });
      updateState({ search: { text: "err" } });
      expect(source.filter?.search).toBeNull();
    });

    it("should hand the source the format each channel draws with", () => {
      const { source, updateState } = setup();
      const channels = [clientLog.channelEntryZ.parse({ channel: 1, precision: 2 })];
      const channelDataTypes = { "1": "float64" };
      updateState({
        channels,
        channelDataTypes,
        search: { text: "1.50", filtered: true },
      });
      expect(source.filter.formats["1"]).toMatchObject({
        precision: 2,
        dataType: "float64",
      });
    });

    it("should filter nothing with an invalid regex", () => {
      const { source, updateState } = setup();
      updateState({ search: { text: "(", mode: "regex", filtered: true } });
      expect(source.filter?.search).toBeNull();
    });

    it("should report how far back a filtered log has searched", () => {
      const { leaf, source, updateState } = setup([makeEntry(5)]);
      source.reached = TimeStamp.seconds(3);
      updateState({ search: { text: "5", filtered: true } });
      expect(leaf.state.searchedTo).toBe(TimeStamp.seconds(3).valueOf().toString());
      source.exhausted = true;
      source.notify();
      expect(leaf.state.searchedTo).toBe("");
    });
  });

  describe("drawn values", () => {
    const BARE = { timestampsHidden: true, channelNamesHidden: true };

    // Returns the text the log copies for one line of the value.
    const drawn = (value: string, overrides: Record<string, unknown> = {}): string => {
      const { leaf } = setup([{ ...makeEntry(0), value }], REGION_500, {
        ...BARE,
        ...overrides,
        selectionStart: 0,
        selectionEnd: 0,
      });
      return leaf.selection().lines[0].text;
    };

    const entry = (overrides: Partial<clientLog.ChannelEntry> = {}) =>
      clientLog.channelEntryZ.parse({ channel: 1, ...overrides });

    it("should draw a value with no format as it arrives", () => {
      expect(drawn("3.14159")).toBe("3.14159");
    });

    it("should draw a number at its precision", () => {
      const props = {
        channels: [entry({ precision: 2 })],
        channelDataTypes: { "1": "float64" },
      };
      expect(drawn("3.14159", props)).toBe("3.14");
    });

    it("should draw a number as it arrives with no precision or notation", () => {
      const props = { channels: [entry()], channelDataTypes: { "1": "float64" } };
      expect(drawn("3.14159", props)).toBe("3.14159");
    });

    it("should draw a number as it arrives before its data type loads", () => {
      expect(drawn("3.14159", { channels: [entry({ precision: 2 })] })).toBe("3.14159");
    });

    it("should draw a value that is not a number as it arrives", () => {
      const props = {
        channels: [entry({ precision: 2 })],
        channelDataTypes: { "1": "float64" },
      };
      expect(drawn("n/a", props)).toBe("n/a");
    });

    it("should draw a timestamp in the format of its channel", () => {
      const time = TimeStamp.seconds(86_400);
      const props = {
        channels: [entry({ timestampConfig: { format: "dateTime", timeZone: "UTC" } })],
        channelDataTypes: { "1": "timestamp" },
      };
      expect(drawn(time.valueOf().toString(), props)).toBe(
        time.toString("dateTime", "UTC"),
      );
    });

    it("should draw a timestamp in the default format for a channel with no entry", () => {
      const time = TimeStamp.seconds(86_400);
      const { format, timeZone } = entry().timestampConfig;
      const props = { channelDataTypes: { "1": "timestamp" } };
      expect(drawn(time.valueOf().toString(), props)).toBe(
        time.toString(format, timeZone),
      );
    });

    it("should draw a timestamp that does not parse as it arrives", () => {
      expect(drawn("soon", { channelDataTypes: { "1": "timestamp" } })).toBe("soon");
    });
  });

  describe("search highlights", () => {
    // The recorder measures each character 8 pixels wide.
    const CHAR = 8;
    const PADDING = 6;
    const BARE = { timestampsHidden: true, channelNamesHidden: true };

    // Returns the highlights drawn, in columns from the left edge of the text.
    const highlights = (
      value: string,
      search: Record<string, unknown>,
      overrides: Record<string, unknown> = BARE,
      region: box.Box = REGION_500,
    ): Array<{ column: number; columns: number }> => {
      const { leaf, recorder } = setup([{ ...makeEntry(0), value }], region, {
        ...overrides,
        search,
      });
      recorder.clear();
      leaf.render();
      return recorder.lower2d.calls
        .filter(({ op }) => op === "rect")
        .map(({ args }) => {
          const [x, , width] = args as number[];
          return { column: (x - PADDING) / CHAR, columns: width / CHAR };
        });
    };

    it("should highlight every match of plain text, in any case", () => {
      const drawn = highlights("an Error, then an error", { text: "error" });
      expect(drawn.map(({ column, columns }) => [column, columns])).toEqual([
        [3, 5],
        [18, 5],
      ]);
    });

    it("should highlight regex matches", () => {
      const drawn = highlights("a1 b22 c333", { text: "\\d+", mode: "regex" });
      expect(drawn.map(({ column, columns }) => [column, columns])).toEqual([
        [1, 1],
        [4, 2],
        [8, 3],
      ]);
    });

    it("should highlight with the filter off or on", () => {
      const off = highlights("abc", { text: "b" });
      const on = highlights("abc", { text: "b", filtered: true });
      expect(on).toEqual(off);
      expect(off).toHaveLength(1);
    });

    it("should highlight the number as the log draws it at its precision", () => {
      const drawn = highlights(
        "3.14159",
        { text: "3.14$", mode: "regex" },
        {
          ...BARE,
          channels: [clientLog.channelEntryZ.parse({ channel: 1, precision: 2 })],
          channelDataTypes: { "1": "float64" },
        },
      );
      expect(drawn.map(({ column, columns }) => [column, columns])).toEqual([[0, 4]]);
    });

    it("should draw nothing for an empty match", () => {
      expect(highlights("abc", { text: "^", mode: "regex" })).toEqual([]);
    });

    it("should highlight nothing for an invalid regex", () => {
      expect(highlights("a(b", { text: "(", mode: "regex" })).toEqual([]);
    });

    it("should start a highlight after the prefix", () => {
      const [drawn] = highlights(
        "abc",
        { text: "b" },
        { timestampsHidden: true, channelNamesHidden: false },
      );
      // The prefix is the channel's name and three spaces.
      expect(drawn.column).toBe("1   ".length + 1);
    });

    it("should give a wide character two columns", () => {
      const [drawn] = highlights("日本 err", { text: "err" });
      expect(drawn).toMatchObject({ column: 5, columns: 3 });
    });

    it("should place a match after the sign of a negative number", () => {
      const [drawn] = highlights("-123", { text: "2" });
      expect(drawn).toMatchObject({ column: 1, columns: 1 });
    });

    it("should split a match across the rows of a wrapped value", () => {
      // 10 columns of text fit in the region.
      const region = box.construct(
        { x: 0, y: 0 },
        { width: PADDING * 2 + 6 + 10 * CHAR, height: 500 },
      );
      const drawn = highlights("aaaaaaaabbbbcc", { text: "bbbb" }, BARE, region);
      expect(drawn.map(({ column, columns }) => [column, columns])).toEqual([
        [8, 2],
        [0, 2],
      ]);
    });
  });

  describe("jump", () => {
    const SEARCH = {
      timestampsHidden: true,
      channelNamesHidden: true,
      search: { text: "err" },
    };

    // Returns count entries, of which the ones at matches match the search.
    const lines = (count: number, matches: number[]): LogEntry[] =>
      Array.from({ length: count }, (_, i) => ({
        ...makeEntry(i),
        value: matches.includes(i) ? `err ${i}` : `ok ${i}`,
      }));

    const jumpTo = (
      updateState: (overrides: Record<string, unknown>) => void,
      direction: string,
      request: number,
    ): void =>
      updateState({ ...SEARCH, scrolling: true, jump: { direction, request } });

    it("should move the view to the newest match before it", () => {
      const { leaf, updateState } = setup(lines(1_000, [20, 150]), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      leaf.render();
      expect(leaf.state.rowEntries).toContain(150);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should show a match when the lines below it wrap", () => {
      const wrapped = lines(1_000, [150]).map((entry, i) =>
        i > 150 ? { ...entry, value: "ok ".repeat(80) } : entry,
      );
      const { leaf, updateState } = setup(wrapped, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      leaf.render();
      expect(leaf.state.rowEntries).toContain(150);
    });

    it("should show the first row of a match that wraps to many rows", () => {
      const tall = lines(1_000, [150]).map((entry, i) =>
        i === 150 ? { ...entry, value: `err ${"x".repeat(1_500)}` } : entry,
      );
      const { leaf, updateState } = setup(tall, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      leaf.render();
      expect(leaf.state.rowEntries).toContain(149);
      expect(leaf.state.rowEntries).toContain(150);
    });

    it("should start the view at a match taller than the view", () => {
      const tall = lines(1_000, [150]).map((entry, i) =>
        i === 150 ? { ...entry, value: `err ${"x".repeat(20_000)}` } : entry,
      );
      const { leaf, updateState } = setup(tall, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      leaf.render();
      expect(leaf.state.rowEntries.slice(1).every((entry) => entry === 150)).toBe(true);
    });

    it("should show a match in a view of one row", () => {
      const oneRow = box.construct({ x: 0, y: 0 }, { width: 500, height: 30 });
      const { leaf, updateState } = setup(lines(1_000, [150]), oneRow, SEARCH);
      jumpTo(updateState, "previous", 1);
      leaf.render();
      expect(leaf.state.rowEntries).toEqual([150]);
    });

    it("should move from the last match in either direction", () => {
      const { leaf, updateState } = setup(lines(1_000, [20, 150]), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      jumpTo(updateState, "previous", 2);
      leaf.render();
      expect(leaf.state.rowEntries).toContain(20);
      expect(leaf.state.rowEntries).not.toContain(150);
      jumpTo(updateState, "next", 3);
      leaf.render();
      expect(leaf.state.rowEntries).toContain(150);
    });

    it("should match the number as the leaf draws it at its precision", () => {
      const numbers = Array.from({ length: 1_000 }, (_, i) => ({
        ...makeEntry(i),
        value: i === 150 ? "3.14159" : "2.71828",
      }));
      const drawn = {
        ...SEARCH,
        search: { text: "3.14$", mode: "regex" },
        channels: [clientLog.channelEntryZ.parse({ channel: 1, precision: 2 })],
        channelDataTypes: { "1": "float64" },
      };
      const { leaf, updateState } = setup(numbers, REGION_500, drawn);
      updateState({
        ...drawn,
        scrolling: true,
        jump: { direction: "previous", request: 1 },
      });
      leaf.render();
      expect(leaf.state.rowEntries).toContain(150);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should scan each held line once while it reads", () => {
      let reads = 0;
      const counted = lines(1_000, []).map((entry) => {
        const { value } = entry;
        return Object.defineProperty({ ...entry }, "value", {
          get: () => {
            reads++;
            return value;
          },
        });
      });
      const { leaf, source, updateState } = setup(counted, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("reading");
      reads = 0;
      source.notify();
      source.notify();
      // The view lays out a screen of lines, far fewer than a scan of all of them.
      expect(reads).toBeLessThan(500);
    });

    it("should find a match that a read inserts among the held lines", () => {
      const held = lines(1_000, []);
      const { leaf, source, updateState } = setup(held, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("reading");
      // Another channel's older page lands between the oldest held line and the view.
      const inserted = { ...makeEntry(500.5), value: "err inserted" };
      source.setEntries([...held.slice(0, 501), inserted, ...held.slice(501)]);
      source.notify();
      expect(leaf.state.jumpStatus).toBe("");
      leaf.render();
      expect(leaf.state.rowEntries).toContain(501);
    });

    it("should match held lines again when their format changes", () => {
      const numbers = Array.from({ length: 1_000 }, (_, i) => ({
        ...makeEntry(i),
        value: i === 900 ? "3.14159" : "2.71828",
      }));
      const entry = (precision: number) =>
        clientLog.channelEntryZ.parse({ channel: 1, precision });
      const base = {
        ...SEARCH,
        search: { text: "3.14$", mode: "regex" },
        channelDataTypes: { "1": "float64" },
        channels: [entry(4)],
      };
      const { leaf, source, updateState } = setup(numbers, REGION_500, base);
      const jumping = {
        ...base,
        scrolling: true,
        jump: { direction: "previous", request: 1 },
      };
      updateState(jumping);
      expect(leaf.state.jumpStatus).toBe("reading");
      updateState({ ...jumping, channels: [entry(2)], jumpStatus: "reading" });
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries).toContain(900);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should stay paused after a scroll down and a jump to the newest lines", () => {
      const { leaf, updateState } = setup(lines(1_000, [20, 998]), REGION_500, SEARCH);
      const at = (wheelPos: number, request: number, direction = "previous") =>
        updateState({
          ...SEARCH,
          wheelPos,
          scrolling: true,
          jump: { direction, request },
        });
      at(0, 1);
      at(0, 2);
      // A scroll down by a few rows leaves the view far above the newest line.
      at(-60, 2);
      at(-60, 3, "next");
      at(-60, 4, "next");
      expect(leaf.state.scrolling).toBe(true);
    });

    it("should read older lines until it finds a match", () => {
      const { leaf, source, updateState } = setup(lines(1_000, []), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(source.loadOlderCalls).toBeGreaterThan(0);
      expect(leaf.state.jumpStatus).toBe("reading");
      const older = { ...makeEntry(-5), value: "err older" };
      source.setEntries([older, ...lines(1_000, [])]);
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries).toContain(0);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should scan an older page whole when the read evicts the view", () => {
      const held = lines(1_000, []);
      const { leaf, source, updateState } = setup(held, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("reading");
      const older = Array.from({ length: 1_000 }, (_, i) => ({
        ...makeEntry(i - 1_000),
        value: i === 500 ? "err older" : `ok ${i}`,
      }));
      // The page fills the log, so the newest held lines and the view leave it.
      source.setEntries([...older, ...held.slice(0, 50)]);
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries).toContain(500);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should not jump back to a line that arrives while it reads", () => {
      const held = lines(1_000, []);
      const { leaf, source, updateState } = setup(held, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("reading");
      source.setEntries([...held, { ...makeEntry(1_000), value: "err live" }]);
      source.notify();
      expect(leaf.state.jumpStatus).toBe("reading");
    });

    it("should report no more matches once the stored lines run out", () => {
      const { leaf, source, updateState } = setup(lines(1_000, []), REGION_500, SEARCH);
      source.exhausted = true;
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("none");
      jumpTo(updateState, "next", 2);
      expect(leaf.state.jumpStatus).toBe("none");
    });

    it("should read newer lines until it finds a match", () => {
      const held = lines(1_000, [20]);
      const { leaf, source, updateState } = setup(held, REGION_500, SEARCH);
      source.live = false;
      jumpTo(updateState, "previous", 1);
      jumpTo(updateState, "next", 2);
      expect(source.loadNewerCalls).toBeGreaterThan(0);
      expect(leaf.state.jumpStatus).toBe("reading");
      source.setEntries([...held, { ...makeEntry(1_000), value: "err" }]);
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries).toContain(1_000);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should stay paused after a jump to a match near the newest line", () => {
      const { leaf, updateState } = setup(lines(1_000, [998]), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.scrolling).toBe(true);
    });

    it("should end a jump that reads when the leaf resumes", () => {
      const { leaf, source, updateState } = setup(lines(1_000, []), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("reading");
      updateState({
        ...SEARCH,
        scrolling: false,
        jump: { direction: "previous", request: 1 },
      });
      expect(leaf.state.jumpStatus).toBe("");
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBe(calls);
    });

    it("should start again from the view when the search changes", () => {
      const { leaf, updateState } = setup(lines(1_000, [20, 150]), REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      jumpTo(updateState, "previous", 2);
      const changed = { ...SEARCH, search: { text: "ERR" } };
      updateState({
        ...changed,
        scrolling: true,
        jump: { direction: "previous", request: 2 },
      });
      updateState({
        ...changed,
        scrolling: true,
        jump: { direction: "previous", request: 3 },
      });
      leaf.render();
      expect(leaf.state.rowEntries).toContain(20);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should start again from the view after the leaf resumes", () => {
      const entries = lines(1_000, [20]);
      const { leaf, source, updateState } = setup(entries, REGION_500, SEARCH);
      jumpTo(updateState, "previous", 1);
      const live = { ...SEARCH, jump: { direction: "previous", request: 1 } };
      updateState({ ...live, scrolling: false });
      // The same entries, with a newer match that arrived live.
      source.setEntries([...entries, { ...makeEntry(1_000), value: "err" }]);
      source.notify();
      jumpTo(updateState, "previous", 2);
      expect(leaf.state.jumpStatus).toBe("");
      leaf.render();
      expect(leaf.state.rowEntries).toContain(1_000);
    });

    it("should resume the source when the leaf resumes with a jump status", () => {
      const { leaf, source, updateState } = setup(lines(1_000, []), REGION_500, SEARCH);
      source.exhausted = true;
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("none");
      const live = {
        ...SEARCH,
        empty: false,
        jumpStatus: "none",
        jump: { direction: "previous", request: 1 },
      };
      updateState({ ...live, scrolling: false });
      expect(source.resumeCalls).toBe(1);
      expect(leaf.state.jumpStatus).toBe("");
    });

    it("should return a paused view to its time when a filtered search changes", () => {
      const entries = lines(400, []);
      const filtered = { ...SEARCH, search: { text: "ok", filtered: true } };
      const { leaf, source, updateState } = setup(entries, REGION_500, filtered);
      const base = { ...filtered, region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 2000, scrolling: true });
      source.exhausted = true;
      updateState({
        ...base,
        wheelPos: 2000,
        scrolling: true,
        search: { text: "err", filtered: true },
        jump: { direction: "previous", request: 1 },
      });
      expect(leaf.state.jumpStatus).toBe("none");
      const time = leaf.entries[leaf.scrollState.offset - 1].timestamp.valueOf();
      source.exhausted = false;
      // The source reloads only its newest entries when the filter changes.
      source.setEntries(entries.slice(350));
      const changed = { ...base, wheelPos: 2000, scrolling: true };
      updateState({
        ...changed,
        search: { text: "o", filtered: true },
        jumpStatus: "none",
        jump: { direction: "previous", request: 1 },
      });
      expect(source.loadOlderCalls).toBeGreaterThan(0);
      source.setEntries(entries);
      source.notify();
      const shown = leaf.entries.filter((e) => e.timestamp.valueOf() <= time);
      expect(leaf.scrollState.offset).toBe(shown.length);
    });

    it("should clear the jump status when the search changes", () => {
      const { leaf, source, updateState } = setup(lines(1_000, []), REGION_500, SEARCH);
      source.exhausted = true;
      jumpTo(updateState, "previous", 1);
      expect(leaf.state.jumpStatus).toBe("none");
      updateState({
        ...SEARCH,
        search: { text: "ok" },
        scrolling: true,
        jump: { direction: "previous", request: 1 },
      });
      expect(leaf.state.jumpStatus).toBe("");
    });
  });

  describe("color handling", () => {
    it("should use gray.l11 as text color when no custom color is set", () => {
      const { leaf } = setup([makeEntry(0)]);
      expect(leaf.state.color).toBeUndefined();
    });

    it("should accept a custom text color", () => {
      const { leaf } = setup([], REGION_500, { color: "#ff0000" });
      expect(leaf.state.color).toEqual(color.construct("#ff0000"));
    });
  });

  describe("visibility", () => {
    it("should request render when visible", () => {
      const { recorder } = setup([makeEntry(0)], REGION_500, {
        visible: true,
      });
      expect(recorder.loopCalls.length).toBeGreaterThan(0);
    });

    it("should skip render when not visible and prevState also not visible", () => {
      const { recorder } = setup([makeEntry(0)], REGION_500, {
        visible: false,
      });
      // On the very first update, both state and prevState have visible=false,
      // so the early return on line 217 fires and no render is requested.
      expect(recorder.loopCalls).toHaveLength(0);
    });

    // Regression: the telem onChange handler requested a render unconditionally, so a
    // hidden log with live data enqueued a render (and its erase cleanup) per frame.
    it("should not request render when telem data arrives while hidden", () => {
      const { source, recorder } = setup([makeEntry(0)], REGION_500, {
        visible: false,
      });
      const before = recorder.loopCalls.length;
      source.push(makeEntry(1));
      source.notify();
      expect(recorder.loopCalls).toHaveLength(before);
    });

    it("should request render when telem data arrives while visible", () => {
      const { source, recorder } = setup([makeEntry(0)], REGION_500, {
        visible: true,
      });
      const before = recorder.loopCalls.length;
      source.push(makeEntry(1));
      source.notify();
      expect(recorder.loopCalls.length).toBeGreaterThan(before);
    });

    // A paused log whose entries all fit clamps its wheel position on every update.
    it("should request a render to erase a paused log when it hides", () => {
      const { h, recorder } = setup([makeEntry(0)]);
      h.setState((s) => ({ ...s, scrolling: true }));
      recorder.clear();
      h.setState((s) => ({ ...s, visible: false }));
      expect(recorder.loopCalls).toHaveLength(1);
    });
  });

  describe("scrollback with continued scrolling", () => {
    it("should adjust offset based on wheel position delta", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });

      const initialOffset = leaf.scrollState.offset;
      expect(initialOffset).toBe(entries.length);

      updateState({
        region: REGION_500,
        wheelPos: 200,
        scrolling: true,
        empty: false,
        visible: true,
      });

      expect(leaf.scrollState.offset).toBeLessThanOrEqual(entries.length);
      expect(leaf.scrollState.offset).toBeGreaterThan(0);
    });

    it("should exit scrollback when offset reaches entry count", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: -5000,
        scrolling: true,
        empty: false,
        visible: true,
      });

      expect(leaf.state.scrolling).toBe(false);
    });
  });

  describe("selection anchoring", () => {
    it("should adjust selection indices when entries are evicted", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 5,
        selectionEnd: 10,
      });

      source.setEntries(entries.slice(3));
      source.notify();

      expect(leaf.state.selectionStart).toBe(2);
      expect(leaf.state.selectionEnd).toBe(7);
    });

    it("should clear selection when all selected entries are evicted", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 0,
        selectionEnd: 2,
      });

      source.setEntries(entries.slice(5));
      source.notify();

      expect(leaf.state.selectionStart).toBe(-1);
      expect(leaf.state.selectionEnd).toBe(-1);
      expect(leaf.selection().lines).toEqual([]);
    });

    it("should not modify selection when no entries are evicted", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 5,
        selectionEnd: 10,
      });

      source.notify();

      expect(leaf.state.selectionStart).toBe(5);
      expect(leaf.state.selectionEnd).toBe(10);
    });

    it("should clamp selectionStart to 0 when partially evicted", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 2,
        selectionEnd: 8,
      });

      // Evict 4 entries — start goes negative, end stays positive
      source.setEntries(entries.slice(4));
      source.notify();

      expect(leaf.state.selectionStart).toBe(0);
      expect(leaf.state.selectionEnd).toBe(4);
    });

    it("should anchor a selection end past the last entry to the last entry", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 5,
        selectionEnd: 30,
      });
      source.setEntries(entries.slice(3));
      source.notify();
      expect(leaf.state.selectionStart).toBe(2);
      expect(leaf.state.selectionEnd).toBe(16);
    });

    it("should end a selection at the top row of a scrolled view", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: true, empty: false });
      updateState({
        scrolling: true,
        empty: false,
        wheelPos: 10 * leaf.lineHeight,
        selectionStart: 90,
        selectionEnd: log.selectRow(0),
      });
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(leaf.state.rowEntries[0]);
      expect(leaf.state.rowEntries.at(-1)).toBe(89);
    });

    it("should keep a row end following the view until the drag ends", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ scrolling: true, empty: false });
      const drag = {
        scrolling: true,
        empty: false,
        selecting: true,
        selectionStart: 90,
        selectionEnd: log.selectRow(0),
      };
      updateState({ ...drag, wheelPos: 5 * leaf.lineHeight });
      leaf.render();
      const firstTop = leaf.state.rowEntries[0];
      expect(leaf.state.selectionEnd).toBe(log.selectRow(0));
      updateState({ ...drag, wheelPos: 10 * leaf.lineHeight });
      leaf.render();
      const top = leaf.state.rowEntries[0];
      expect(top).toBeLessThan(firstTop);
      expect(leaf.selection().lines).toHaveLength(90 - top + 1);
      updateState({ ...drag, wheelPos: 10 * leaf.lineHeight, selecting: false });
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(top);
    });

    it("should end a selection at the last row for a row past it", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({
        empty: false,
        selectionStart: 50,
        selectionEnd: log.selectRow(1_000),
      });
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(99);
    });

    it("should end a selection at a row inside the view", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({ empty: false, selectionStart: 50, selectionEnd: log.selectRow(3) });
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(leaf.state.rowEntries[3]);
    });

    it("should keep select-all open while rendering", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);
      updateState({
        empty: false,
        selectionStart: 0,
        selectionEnd: log.SELECT_ALL_END,
      });
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(log.SELECT_ALL_END);
    });

    it("should keep a selection end at a row open while entries arrive", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({
        empty: false,
        selectionStart: 5,
        selectionEnd: log.selectRow(1_000),
      });
      source.setEntries([...entries, makeEntry(20)]);
      source.notify();
      leaf.render();
      expect(leaf.state.selectionEnd).toBe(20);
    });

    it("should keep select-all open while entries are evicted", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 0,
        selectionEnd: log.SELECT_ALL_END,
      });
      source.setEntries([...entries.slice(3), makeEntry(20)]);
      source.notify();
      expect(leaf.state.selectionStart).toBe(0);
      expect(leaf.state.selectionEnd).toBe(log.SELECT_ALL_END);
    });

    it("should keep select-all on every entry when older entries land", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i + 5));
      const { leaf, source, updateState } = setup(entries);
      updateState({ selectionStart: 0, selectionEnd: log.SELECT_ALL_END });
      const older = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      source.setEntries([...older, ...entries]);
      source.notify();
      expect(leaf.state.selectionStart).toBe(0);
      expect(leaf.selection().lines).toHaveLength(25);
    });

    it("should follow the selected entries when an entry lands before them", () => {
      const entries = Array.from({ length: 20 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
        selectionStart: 5,
        selectionEnd: 10,
      });
      const earlier = { ...makeEntry(2), value: "earlier" };
      source.setEntries([...entries.slice(0, 3), earlier, ...entries.slice(3)]);
      source.notify();
      expect(leaf.state.selectionStart).toBe(6);
      expect(leaf.state.selectionEnd).toBe(11);
    });
  });

  describe("scrollback anchoring", () => {
    it("should reduce scroll offset when entries are evicted during scrollback", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });

      const offsetBeforeEviction = leaf.scrollState.offset;

      source.setEntries(entries.slice(10));
      source.notify();

      expect(leaf.scrollState.offset).toBe(offsetBeforeEviction - 10);
    });

    it("should keep the paused view on its entries when an entry lands before them", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });
      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });
      const before = leaf.scrollState.offset;
      const earlier = { ...makeEntry(10), value: "earlier" };
      source.setEntries([...entries.slice(0, 11), earlier, ...entries.slice(11)]);
      source.notify();
      expect(leaf.scrollState.offset).toBe(before + 1);
    });
  });

  describe("older entries", () => {
    const pause = (wheelPos: number) => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos, scrolling: true });
      return source;
    };

    it("should not read older entries while the view is far from the oldest", () => {
      expect(pause(0).loadOlderCalls).toBe(0);
    });

    it("should read older entries when the paused view nears the oldest", () => {
      expect(pause(20_000).loadOlderCalls).toBeGreaterThan(0);
    });

    it("should read no older entries while the log is out of view", () => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: false };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 20_000, scrolling: true });
      source.notify();
      expect(source.loadOlderCalls).toBe(0);
    });

    it("should read on after a change that adds no lines", () => {
      const source = pause(20_000);
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBeGreaterThan(calls);
    });

    it("should wait for a scroll after a page the filter kept no lines of", () => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 20_000, scrolling: true });
      source.stalled = true;
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBe(calls);
      updateState({ ...base, wheelPos: 20_100, scrolling: true });
      expect(source.loadOlderCalls).toBeGreaterThan(calls);
    });

    it("should read on through a stalled page while matches do not fill the view", () => {
      const entries = Array.from({ length: 3 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = {
        region: REGION_500,
        empty: false,
        visible: true,
        search: { text: "1", filtered: true },
      };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      source.stalled = true;
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBeGreaterThan(calls);
    });

    it("should wait for a scroll after a stalled page when wrapped matches fill the view", () => {
      const entries = Array.from({ length: 3 }, (_, i) => ({
        ...makeEntry(i),
        value: "1".repeat(2_000),
      }));
      const { source, updateState } = setup(entries);
      const base = {
        region: REGION_500,
        empty: false,
        visible: true,
        search: { text: "1", filtered: true },
      };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      source.stalled = true;
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBe(calls);
    });

    it("should wait for a scroll after a stalled page when matches fill the view", () => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = {
        region: REGION_500,
        empty: false,
        visible: true,
        search: { text: "1", filtered: true },
      };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 100_000, scrolling: true });
      source.stalled = true;
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBe(calls);
    });

    it("should read newer entries when the paused view nears the newest", () => {
      expect(pause(0).loadNewerCalls).toBeGreaterThan(0);
    });

    it("should not read newer entries after the view moves far from the newest", () => {
      expect(pause(20_000).loadNewerCalls).toBe(1);
    });

    it("should stay paused at the newest entry of a source that is not live", () => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { leaf, source, updateState } = setup(entries);
      source.live = false;
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      updateState({ ...base, wheelPos: 200, scrolling: true });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      expect(leaf.state.scrolling).toBe(true);
    });

    it("should resume the source when the log leaves its paused view", () => {
      const entries = Array.from({ length: 1000 }, (_, i) => makeEntry(i));
      const { source, updateState } = setup(entries);
      const base = { region: REGION_500, empty: false, visible: true };
      updateState({ ...base, wheelPos: 0, scrolling: false });
      updateState({ ...base, wheelPos: 0, scrolling: true });
      expect(source.resumeCalls).toBe(0);
      updateState({ ...base, wheelPos: 0, scrolling: false });
      expect(source.resumeCalls).toBe(1);
    });

    it("should not read older entries while live", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { source } = setup(entries);
      source.notify();
      expect(source.loadOlderCalls).toBe(0);
    });
  });

  describe("filtered stored samples", () => {
    // More stored samples than a log reads when it opens.
    const STORED = 12_500;
    const START = TimeStamp.seconds(1_000_000);
    const FEED = {
      batchDebounce: TimeSpan.milliseconds(5),
      removalDelay: TimeSpan.ZERO,
    };
    const POLL = { timeout: 5000, interval: 5 };
    const closers: Array<() => Promise<void> | void> = [];
    afterEach(async () => {
      for (const close of closers.splice(0).reverse()) await close();
    });

    // Opens a live log that shows only the lines with ERROR, over a channel whose
    // sample i holds text(i).
    const open = (text: (i: number) => string, visible = true) => {
      const core = new SyntheticCore({
        rate: 10,
        start: START,
        now: START.add(TimeSpan.seconds(STORED / 10)),
        text,
      });
      const [{ key }] = core.data;
      core.retype(key, DataType.STRING);
      const client = telemTest.createClient(core, FEED);
      closers.push(async () => await client.feed.close());
      const source = new StreamMultiChannelLog(client, { channels: [] });
      closers.push(() => source.cleanup());
      const testId = `log-test-${++testIdCounter}`;
      closers.push(telemTest.registerInstance(testId, source));
      const { component: leaf } = renderAether(log.Log, {
        state: log.logStateZ.parse(
          baseInput(testId, REGION_500, {
            visible,
            channels: [clientLog.channelEntryZ.parse({ channel: key })],
            search: { text: "ERROR", filtered: true },
          }),
        ),
        theming: { theme: THEME, fontURLs: [] },
        render: canvasTest.record(),
      });
      return { core, source, leaf };
    };

    it("should show the matching lines older than the newest samples", async () => {
      const { leaf } = open((i) => (i < 100 ? `ERROR ${i}` : `ok ${i}`));
      await expect
        .poll(() => leaf.entries.map(({ value }) => value), POLL)
        .toEqual(Array.from({ length: 100 }, (_, i) => `ERROR ${i}`));
      expect(leaf.state.empty).toBe(false);
    });

    it("should read back to the first sample when no line matches", async () => {
      const { core, source, leaf } = open((i) => `ok ${i}`);
      // Every state the log sends while it reads must show it loading.
      let gap = false;
      const setState = leaf.setState.bind(leaf);
      vi.spyOn(leaf, "setState").mockImplementation((next) => {
        setState(next);
        if (!leaf.state.blank && !source.exhausted) gap = true;
      });
      await expect.poll(() => source.exhausted, POLL).toBe(true);
      expect(gap).toBe(false);
      const { reads } = core;
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(core.reads).toBe(reads);
      expect(leaf.entries).toEqual([]);
      expect(leaf.state.empty).toBe(true);
    });

    it("should read no older samples while out of view", async () => {
      const { core, source } = open((i) => (i < 100 ? `ERROR ${i}` : `ok ${i}`), false);
      // The first read of the channel finds how far back its samples go.
      await expect.poll(() => source.reached, POLL).not.toBeNull();
      const { reads } = core;
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(core.reads).toBe(reads);
      expect(source.exhausted).toBe(false);
    });
  });

  describe("position", () => {
    const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
    const positionOf = ({ timestamp }: LogEntry): string =>
      timestamp.valueOf().toString();

    it("should return a log that mounts paused to its position", () => {
      const { leaf, source } = setup(entries, REGION_500, {
        scrolling: true,
        position: positionOf(entries[120]),
      });
      source.notify();
      expect(leaf.scrollState).toMatchObject({ offset: 121, tail: 0 });
    });

    it("should stay at the last entry of a time that entries share", () => {
      const shared = [...entries.slice(0, 121), makeEntry(120), ...entries.slice(121)];
      const { leaf, source } = setup(shared, REGION_500, {
        scrolling: true,
        position: positionOf(entries[120]),
      });
      source.notify();
      expect(leaf.scrollState.offset).toBe(122);
    });

    it("should load older entries until they reach the position", () => {
      const { leaf, source } = setup(entries.slice(50), REGION_500, {
        scrolling: true,
        position: positionOf(entries[100]),
      });
      source.setEntries(entries.slice(150));
      source.notify();
      expect(source.loadOlderCalls).toBeGreaterThan(0);
      source.setEntries([...entries]);
      source.notify();
      expect(leaf.scrollState.offset).toBe(101);
    });

    it("should keep reading toward the position through a stalled page", () => {
      const { source } = setup(entries.slice(50), REGION_500, {
        scrolling: true,
        position: positionOf(entries[100]),
      });
      source.stalled = true;
      source.setEntries(entries.slice(150));
      const calls = source.loadOlderCalls;
      source.notify();
      expect(source.loadOlderCalls).toBeGreaterThan(calls);
    });

    it("should show the oldest entries when no stored sample reaches back", () => {
      const { leaf, source } = setup(entries.slice(150), REGION_500, {
        scrolling: true,
        position: positionOf(entries[100]),
      });
      source.exhausted = true;
      source.notify();
      leaf.render();
      const bottom = leaf.state.rowEntries.at(-1) ?? -1;
      expect(leaf.state.position).toBe(positionOf(entries[150 + bottom]));
    });

    it("should stop at the oldest entry once the reads pass the position", () => {
      const { leaf, source } = setup(entries.slice(150), REGION_500, {
        scrolling: true,
        position: positionOf(entries[100]),
      });
      source.reached = entries[90].timestamp;
      source.notify();
      leaf.render();
      const bottom = leaf.state.rowEntries.at(-1) ?? -1;
      expect(leaf.state.position).toBe(positionOf(entries[150 + bottom]));
    });

    it("should leave the view to a wheel that moves while the log waits", () => {
      const { h, leaf, source } = setup(entries.slice(150), REGION_500, {
        scrolling: true,
        position: positionOf(entries[100]),
      });
      source.notify();
      h.setState((s) => ({ ...s, wheelPos: s.wheelPos - leaf.lineHeight }));
      source.setEntries([...entries]);
      source.notify();
      expect(leaf.scrollState.offset).not.toBe(101);
    });

    it("should ignore the position of a log that is not paused", () => {
      const { leaf, source } = setup(entries, REGION_500, {
        position: positionOf(entries[120]),
      });
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries.at(-1)).toBe(199);
      expect(leaf.state.position).toBe("");
    });

    it("should report the entry at the bottom of a paused view", () => {
      const { h, leaf } = setup(entries);
      h.setState((s) => ({ ...s, scrolling: true }));
      h.setState((s) => ({ ...s, wheelPos: s.wheelPos + leaf.lineHeight * 3 }));
      leaf.render();
      expect(leaf.state.position).toBe(positionOf(entries[196]));
    });

    it("should clear the position when the log resumes", () => {
      const { h, leaf } = setup(entries);
      h.setState((s) => ({ ...s, scrolling: true }));
      leaf.render();
      h.setState((s) => ({ ...s, scrolling: false }));
      leaf.render();
      expect(leaf.state.position).toBe("");
    });
  });

  describe("after the 2D canvases are restored", () => {
    it("should request a render until deleted", () => {
      const { h, recorder } = setup([makeEntry(1)]);
      recorder.clear();
      recorder.restore2D();
      expect(recorder.loopCalls).toHaveLength(1);
      h.unmount();
      recorder.clear();
      recorder.restore2D();
      expect(recorder.loopCalls).toEqual([]);
    });

    it("should not request a render while hidden", () => {
      const { recorder, updateState } = setup([makeEntry(1)]);
      updateState({ visible: false });
      recorder.clear();
      recorder.restore2D();
      expect(recorder.loopCalls).toEqual([]);
    });
  });

  describe("render", () => {
    it("should return undefined for zero-area region", () => {
      const zeroRegion = box.construct({ x: 0, y: 0 }, { width: 0, height: 0 });
      const { leaf } = setup([makeEntry(0)], zeroRegion);
      const result = leaf.render();
      expect(result).toBeUndefined();
    });

    it("should return a cleanup function when not visible", () => {
      const { leaf } = setup([makeEntry(0)], REGION_500, {
        visible: false,
      });
      const result = leaf.render();
      expect(result).toBeTypeOf("function");
    });

    it("should return a cleanup function when visible with entries", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries);
      const result = leaf.render();
      expect(result).toBeTypeOf("function");
    });
  });

  describe("render with scrollback", () => {
    it("should render a paused log whose new source has fewer entries", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, h, updateState } = setup(entries);
      updateState({ empty: false, wheelPos: 0 });
      updateState({ empty: false, wheelPos: 0, scrolling: true });
      const testId = `log-test-${++testIdCounter}`;
      const source = new logTest.MockSource();
      source.push(makeEntry(0), makeEntry(1));
      logTest.registerMockSource(testId, source);
      h.setState(() =>
        log.logStateZ.parse(
          baseInput(testId, REGION_500, { empty: false, wheelPos: 0, scrolling: true }),
        ),
      );
      expect(leaf.render()).toBeTypeOf("function");
      expect(leaf.state.rowEntries).toEqual([0, 0, 1]);
    });

    it("should render the correct slice when scrolled back", () => {
      const entries = Array.from({ length: 100 }, (_, i) => makeEntry(i));
      const { leaf, updateState } = setup(entries);

      updateState({
        region: REGION_500,
        wheelPos: 0,
        scrolling: false,
        empty: true,
        visible: true,
      });

      updateState({
        region: REGION_500,
        wheelPos: 100,
        scrolling: true,
        empty: false,
        visible: true,
      });

      const result = leaf.render();
      expect(result).toBeTypeOf("function");
      expect(leaf.state.rowEntries[0]).toBeLessThan(entries.length);
    });
  });

  describe("channel configs and formatting", () => {
    it("should format entries with channel names when channelNamesHidden is false", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i, 1));
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "Sensor1" },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).toContain("Sensor1");
    });

    it("should format entries without channel names when channelNamesHidden is true", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i, 1));
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: true,
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).not.toContain("Sensor1");
    });

    it("should put two spaces after the time and three before the value", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "v" },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "log" },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).toMatch(/\d{2}:\d{2}:\d{2} {2}log {3}v$/);
    });

    describe("timestamp channels", () => {
      const NANOS = BigInt(TimeStamp.seconds(1).valueOf());
      const copied = (channels: clientLog.ChannelEntry[]): string => {
        const entries = [
          { channelKey: 1, timestamp: TimeStamp.seconds(1), value: String(NANOS) },
        ];
        const { leaf } = setup(entries, REGION_500, {
          channels,
          channelDataTypes: { "1": "timestamp" },
          timestampsHidden: true,
          channelNamesHidden: true,
          selectionStart: 0,
          selectionEnd: 0,
        });
        leaf.render();
        return leaf.selection().lines[0].text;
      };

      it("should format the value with the channel's timestamp config", () => {
        const entry = clientLog.channelEntryZ.parse({
          channel: 1,
          timestampConfig: { format: "ISO", timeZone: "UTC" },
        });
        expect(copied([entry])).toBe(new TimeStamp(NANOS).toString("ISO", "UTC"));
      });

      it("should use the default format for a channel with no entry", () => {
        expect(copied([])).toBe(new TimeStamp(NANOS).toString("preciseDate", "local"));
      });
    });

    it("should apply precision formatting when channelConfig has precision", () => {
      const entries: LogEntry[] = [
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "3.14159265",
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channels: [
          clientLog.channelEntryZ.parse({
            channel: 1,
            precision: 2,
          }),
        ],
        channelDataTypes: { "1": "float64" },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).toContain("3.14");
    });

    it("should show the value as it arrives when the precision is absent", () => {
      const entries: LogEntry[] = [
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "3.14159265",
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf)).toContain("3.14159265");
    });

    it("should apply scientific notation when configured", () => {
      const entries: LogEntry[] = [
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "12345",
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channels: [
          clientLog.channelEntryZ.parse({
            channel: 1,
            notation: "scientific",
            precision: 2,
          }),
        ],
        channelDataTypes: { "1": "float64" },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      // Should contain scientific notation (uses unicode ᴇ)
      expect(selectedText(leaf)).toMatch(/[eEᴇ]/);
    });

    it("should render continuation entries without name/timestamp but aligned to the value column", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "hello" },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "world",
          continuation: true,
        },
        { channelKey: 1, timestamp: TimeStamp.milliseconds(2000), value: "again" },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        timestampsHidden: true,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "log" },
        selectionStart: 0,
        selectionEnd: 2,
      });
      leaf.render();
      const lines = leaf.selection().lines.map((l) => l.text);
      expect(lines[0]).toContain("log");
      expect(lines[0]).toContain("hello");
      // Continuation: no name, but leading whitespace preserves value alignment.
      expect(lines[1]).not.toContain("log");
      expect(lines[1]).toMatch(/^\s+world$/);
      expect(lines[1].indexOf("world")).toBe(lines[0].indexOf("hello"));
      expect(lines[2]).toContain("log");
      expect(lines[2]).toContain("again");
    });

    it("should render an entry with empty value but no continuation flag with its prefix intact", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "" },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        timestampsHidden: true,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "log" },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      const [line] = leaf.selection().lines.map((l) => l.text);
      expect(line).toContain("log");
    });

    it("should render a three-line continuation group with consistent alignment", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "first" },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "second",
          continuation: true,
        },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "third",
          continuation: true,
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        timestampsHidden: false,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "sensor" },
        selectionStart: 0,
        selectionEnd: 2,
      });
      leaf.render();
      const lines = leaf.selection().lines.map((l) => l.text);
      expect(lines[0]).toContain("sensor");
      expect(lines[0]).toContain("first");
      const valueCol = lines[0].indexOf("first");
      expect(lines[1]).not.toContain("sensor");
      expect(lines[1].indexOf("second")).toBe(valueCol);
      expect(lines[2]).not.toContain("sensor");
      expect(lines[2].indexOf("third")).toBe(valueCol);
    });

    it("should render continuation with both timestamp and channel name hidden", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "line1" },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "line2",
          continuation: true,
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: true,
        timestampsHidden: true,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        selectionStart: 0,
        selectionEnd: 1,
      });
      leaf.render();
      const lines = leaf.selection().lines.map((l) => l.text);
      expect(lines[0]).toBe("line1");
      expect(lines[1]).toBe("line2");
    });

    it("should render continuation entries interleaved between different channels", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "a1" },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "a2",
          continuation: true,
        },
        { channelKey: 2, timestamp: TimeStamp.milliseconds(1000), value: "b1" },
        {
          channelKey: 2,
          timestamp: TimeStamp.milliseconds(1000),
          value: "b2",
          continuation: true,
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        timestampsHidden: true,
        channels: [
          clientLog.channelEntryZ.parse({ channel: 1 }),
          clientLog.channelEntryZ.parse({ channel: 2 }),
        ],
        channelNames: { "1": "chA", "2": "chB" },
        selectionStart: 0,
        selectionEnd: 3,
      });
      leaf.render();
      const lines = leaf.selection().lines.map((l) => l.text);
      expect(lines[0]).toContain("chA");
      expect(lines[0]).toContain("a1");
      expect(lines[1]).not.toContain("chA");
      expect(lines[1]).toContain("a2");
      expect(lines[2]).toContain("chB");
      expect(lines[2]).toContain("b1");
      expect(lines[3]).not.toContain("chB");
      expect(lines[3]).toContain("b2");
    });

    it("should render a continuation entry with an empty value as a blank aligned line", () => {
      const entries: LogEntry[] = [
        { channelKey: 1, timestamp: TimeStamp.milliseconds(1000), value: "data" },
        {
          channelKey: 1,
          timestamp: TimeStamp.milliseconds(1000),
          value: "",
          continuation: true,
        },
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        timestampsHidden: true,
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelNames: { "1": "log" },
        selectionStart: 0,
        selectionEnd: 1,
      });
      leaf.render();
      const lines = leaf.selection().lines.map((l) => l.text);
      expect(lines[0]).toContain("log");
      expect(lines[0]).toContain("data");
      expect(lines[1]).not.toContain("log");
      expect(lines[1]).toMatch(/^\s*$/);
      expect(lines[1].length).toBe(lines[0].indexOf("data"));
    });
  });

  describe("number formatting", () => {
    // Returns the value drawn for a sample of a channel with the given settings.
    const shown = (
      value: string,
      dataType: string | undefined,
      overrides: Partial<clientLog.ChannelEntry>,
    ): string => {
      const { leaf, recorder } = setup(
        [{ ...makeEntry(0), value }],
        box.construct({ x: 0, y: 0 }, { width: 1000, height: 500 }),
        {
          channels: [
            clientLog.channelEntryZ.parse({
              channel: 1,
              ...overrides,
            }),
          ],
          channelDataTypes: dataType == null ? {} : { "1": dataType },
          channelNamesHidden: true,
          timestampsHidden: true,
        },
      );
      recorder.clear();
      leaf.render();
      return recorder.lower2d.calls
        .filter(({ op }) => op === "fillText")
        .map(({ args }) => String(args[0]))
        .join("");
    };

    it("should keep the text of a string channel with a precision", () => {
      expect(shown("12 volts", "string", { precision: 2 })).toBe("12 volts");
    });

    it("should keep the text of a string channel with a notation", () => {
      expect(shown("1234", "string", { notation: "scientific" })).toBe("1234");
    });

    it("should keep the value of a boolean channel with a precision", () => {
      expect(shown("true", "boolean", { precision: 2 })).toBe("true");
    });

    it("should keep a float sample of a channel that became an integer", () => {
      expect(shown("3.14", "int32", { precision: 2 })).toBe("3.14");
    });

    it("should keep text of a channel that became a float", () => {
      expect(shown("12 volts", "float32", { precision: 2 })).toBe("12 volts");
    });

    it("should keep a blank line of a channel that became a float", () => {
      expect(shown("  ", "float32", { precision: 2 })).toBe("  ");
    });

    it("should show the raw value before the data type loads", () => {
      expect(shown("3.14159", undefined, { precision: 2 })).toBe("3.14159");
    });

    it("should apply a precision to a float channel", () => {
      expect(shown("3.14159", "float64", { precision: 2 })).toBe("3.14");
    });

    it("should keep every digit at auto precision in scientific notation", () => {
      expect(shown("1234.5", "float64", { notation: "scientific" })).toBe("1.2345ᴇ3");
    });

    it("should keep every digit at auto precision in engineering notation", () => {
      expect(shown("12345.6", "float64", { notation: "engineering" })).toBe(
        "12.3456ᴇ3",
      );
    });

    it("should keep every digit of a large integer at a precision", () => {
      expect(shown("9007199254740993", "int64", { precision: 1 })).toBe(
        "9007199254740993.0",
      );
    });

    it("should keep every digit of a large integer at auto precision", () => {
      expect(shown("18446744073709551615", "uint64", { notation: "scientific" })).toBe(
        "1.8446744073709551615ᴇ19",
      );
    });
  });

  describe("time-based scrollbar", () => {
    const paused = (wheelPos: number, region: box.Box = REGION_500) => {
      const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
      const { leaf, recorder, source, updateState } = setup(entries, region);
      source.timeRange = new TimeRange(
        TimeStamp.milliseconds(-1_000_000),
        entries[199].timestamp,
      );
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      if (wheelPos !== 0) updateState({ scrolling: true, empty: false, wheelPos });
      recorder.clear();
      leaf.render();
      return findThumb(recorder);
    };

    it("should pin the thumb to the bottom at the newest time", () => {
      const thumb = paused(0);
      assert(thumb != null);
      expect(thumb.y + thumb.height).toBeCloseTo(box.bottom(REGION_500), 0);
    });

    it("should keep the thumb inside a track shorter than its minimum height", () => {
      const region = box.construct({ x: 0, y: 0 }, { width: 400, height: 30 });
      const thumb = paused(0, region);
      assert(thumb != null);
      expect(thumb.y).toBeGreaterThanOrEqual(0);
      expect(thumb.height).toBeLessThanOrEqual(30);
    });

    it("should keep the thumb when the view spans the times but hides lines", () => {
      const entries = Array.from({ length: 200 }, (_, i) => ({
        ...makeEntry(i),
        timestamp: TimeStamp.milliseconds(i === 199 ? 2_000 : 1_000),
      }));
      const { leaf, recorder, source, updateState } = setup(entries);
      source.timeRange = new TimeRange(entries[0].timestamp, entries[199].timestamp);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      recorder.clear();
      leaf.render();
      expect(findThumb(recorder)).not.toBeNull();
    });

    it("should sit by time, not by the lines held", () => {
      // The oldest entry held is most of the way down the stored times.
      const thumb = paused(100_000);
      assert(thumb != null);
      expect(thumb.y).toBeGreaterThan(box.height(REGION_500) * 0.75);
    });
  });

  describe("wide characters", () => {
    const rowsOf = (value: string): number => {
      const { leaf } = setup([{ ...makeEntry(0), value }]);
      leaf.render();
      return leaf.state.rowEntries.length;
    };

    it("should keep an empty value at every width", () => {
      for (let width = 20; width <= 160; width += 2) {
        const region = box.construct({ x: 0, y: 0 }, { width, height: 500 });
        const { leaf } = setup([{ ...makeEntry(0), value: "" }], region);
        leaf.render();
        expect(leaf.state.rowEntries).toContain(0);
      }
    });

    it("should give a wide character two columns", () => {
      const ascii = rowsOf("a".repeat(2_000));
      const wide = rowsOf("日".repeat(1_000));
      expect(Math.abs(wide - ascii)).toBeLessThanOrEqual(1);
    });

    it("should keep every character of a wide value", () => {
      const value = "日本語a".repeat(60);
      const { leaf, recorder } = setup([{ ...makeEntry(0), value }], REGION_500);
      recorder.clear();
      leaf.render();
      const drawn = recorder.lower2d.calls
        .filter(({ op }) => op === "fillText")
        .map(({ args }) => String(args[0]))
        .filter((text) => /[日本語]/.test(text));
      expect(drawn.length).toBeGreaterThan(1);
      expect(drawn.join("")).toBe(value);
    });
  });

  describe("scrolling through a wrapped value", () => {
    const LONG = Array.from({ length: 2_000 }, (_, i) => `w${i}`).join(" ");
    const pausedRows = (wheelPos: number) => {
      const entries = [makeEntry(0), { ...makeEntry(1), value: LONG }, makeEntry(2)];
      const { leaf, recorder, updateState } = setup(entries);
      updateState({ empty: false, wheelPos: 0 });
      updateState({ empty: false, wheelPos: 0, scrolling: true });
      for (let wheel = 0; wheel <= wheelPos; wheel += leaf.lineHeight)
        updateState({ empty: false, wheelPos: wheel, scrolling: true });
      recorder.clear();
      leaf.render();
      return {
        leaf,
        recorder,
        updateState,
        texts: recorder.lower2d.calls
          .filter(({ op }) => op === "fillText")
          .map(({ args }) => String(args[0])),
      };
    };

    it("should show the end of the value before scrolling", () => {
      const { texts } = pausedRows(0);
      expect(texts.some((t) => t.includes("w1999"))).toBe(true);
      expect(texts.some((t) => t.startsWith("w0 "))).toBe(false);
    });

    it("should reach the start of the value by scrolling row by row", () => {
      const { texts } = pausedRows(100_000);
      expect(texts.some((t) => t.startsWith("w0 "))).toBe(true);
    });

    it("should draw a thumb that moves through one value", () => {
      const thumbY = (wheelPos: number): number | undefined => {
        const { recorder } = pausedRows(wheelPos);
        return findThumb(recorder)?.y;
      };
      const [bottom, top] = [thumbY(0), thumbY(100_000)];
      expect(bottom).toBeDefined();
      expect(top).toBeLessThan(bottom!);
    });

    it("should keep scrolling after a resize shrinks the value", () => {
      const { leaf, updateState } = pausedRows(100_000);
      const { tail } = leaf.scrollState;
      expect(tail).toBeGreaterThan(0);
      leaf.entries[1] = { ...leaf.entries[1], value: "short" };
      updateState({
        empty: false,
        wheelPos: 100_000 + leaf.lineHeight,
        scrolling: true,
      });
      expect(leaf.scrollState.tail).toBe(0);
    });

    it("should show the entries of a log mounted paused", () => {
      const { leaf } = setup([makeEntry(0), makeEntry(1)], REGION_500, {
        scrolling: true,
      });
      leaf.render();
      expect(leaf.state.rowEntries).toContain(1);
    });

    it("should show entries that reach a log mounted paused", () => {
      const { leaf, source } = setup([], REGION_500, { scrolling: true });
      source.setEntries([makeEntry(0), makeEntry(1)]);
      source.notify();
      leaf.render();
      expect(leaf.state.rowEntries).toContain(1);
    });

    it("should reach the entry above the value", () => {
      const { leaf } = pausedRows(100_000);
      expect(leaf.state.rowEntries[0]).toBe(0);
    });
  });

  describe("days", () => {
    const entry = (date: string): LogEntry => ({
      channelKey: 1,
      timestamp: new TimeStamp(new Date(date)),
      value: "v",
    });
    const shown = (recorder: ReturnType<typeof canvasTest.record>): string[] =>
      recorder.lower2d.calls
        .filter(({ op }) => op === "fillText")
        .map(({ args }) => String(args[0]));

    it("should name the day above the first entry", () => {
      const { leaf, recorder } = setup([entry("2026-11-04T12:00:00")]);
      leaf.render();
      expect(shown(recorder)).toContain("Wed, Nov 4, 2026");
    });

    it("should show a day row where the day changes", () => {
      const entries = [entry("2026-11-03T23:00:00"), entry("2026-11-04T01:00:00")];
      const { leaf, recorder } = setup(entries);
      leaf.render();
      const texts = shown(recorder);
      expect(texts).toContain("Tue, Nov 3, 2026");
      expect(texts).toContain("Wed, Nov 4, 2026");
    });

    it("should show one day row for entries of one day", () => {
      const entries = [entry("2026-11-04T01:00:00"), entry("2026-11-04T23:00:00")];
      const { leaf, recorder } = setup(entries);
      leaf.render();
      expect(shown(recorder).filter((t) => t.includes("2026"))).toHaveLength(1);
    });

    describe("time zone", () => {
      it("should split day rows at midnight in UTC", () => {
        const entries = [entry("2026-11-03T23:00:00Z"), entry("2026-11-04T01:00:00Z")];
        const { leaf, recorder } = setup(entries, REGION_500, { timeZone: "UTC" });
        leaf.render();
        const texts = shown(recorder);
        expect(texts).toContain("Tue, Nov 3, 2026");
        expect(texts).toContain("Wed, Nov 4, 2026");
      });

      it("should show one day row for entries of one UTC day", () => {
        const entries = [entry("2026-11-04T01:00:00Z"), entry("2026-11-04T23:00:00Z")];
        const { leaf, recorder } = setup(entries, REGION_500, { timeZone: "UTC" });
        leaf.render();
        expect(shown(recorder).filter((t) => t.includes("2026"))).toEqual([
          "Wed, Nov 4, 2026",
        ]);
      });

      it("should show line times and copied dates in UTC", () => {
        const { leaf } = setup([entry("2026-01-05T01:02:03Z")], REGION_500, {
          timeZone: "UTC",
          selectionStart: 0,
          selectionEnd: 0,
        });
        leaf.render();
        expect(leaf.selection().lines[0].text).toMatch(/^2026-01-05 01:02:03/);
      });

      it("should default to local time", () => {
        const { leaf } = setup([entry("2026-01-05T01:02:03")], REGION_500, {
          selectionStart: 0,
          selectionEnd: 0,
        });
        leaf.render();
        expect(leaf.state.timeZone).toBe("local");
        expect(leaf.selection().lines[0].text).toMatch(/^2026-01-05 01:02:03/);
      });
    });

    it("should show no day rows when timestamps are hidden", () => {
      const { leaf, recorder } = setup([entry("2026-11-04T12:00:00")], REGION_500, {
        timestampsHidden: true,
      });
      leaf.render();
      expect(shown(recorder).filter((t) => t.includes("2026"))).toHaveLength(0);
    });

    it("should keep the date on copied lines", () => {
      const entries = [entry("2026-01-05T01:00:00"), entry("2026-01-05T23:00:00")];
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 0,
        selectionEnd: 1,
      });
      leaf.render();
      expect(leaf.selection().lines[0].text).toMatch(/^2026-01-05 01:00:00/);
    });

    it("should keep dates off copied lines when timestamps are hidden", () => {
      const { leaf } = setup([entry("2026-01-05T12:00:00")], REGION_500, {
        timestampsHidden: true,
        channelNamesHidden: true,
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(leaf.selection().lines[0].text).toBe("v");
    });
  });

  describe("per-frame selection cost", () => {
    it("should cover entries that arrive after a select-all", () => {
      const { leaf, source, updateState } = setup([makeEntry(0)]);
      updateState({ selectionStart: 0, selectionEnd: log.SELECT_ALL_END });
      source.push(makeEntry(1));
      source.notify();
      expect(leaf.selection().lines).toHaveLength(2);
    });

    const countReads = (count: number) => {
      const reads = { count: 0 };
      const entries = Array.from({ length: count }, (_, i) =>
        Object.defineProperty(makeEntry(i), "value", {
          get: () => {
            reads.count++;
            return String(i);
          },
        }),
      );
      return { reads, entries };
    };

    it("should not read the selected entries off screen on a frame", () => {
      const small = countReads(1_000);
      const large = countReads(20_000);
      const frameReads = ({ reads, entries }: typeof small): number => {
        const { leaf } = setup(entries, REGION_500, {
          selectionStart: 0,
          selectionEnd: log.SELECT_ALL_END,
        });
        reads.count = 0;
        leaf.render();
        return reads.count;
      };
      expect(frameReads(large)).toBe(frameReads(small));
    });
  });

  describe("part of a line", () => {
    // The recorder measures each character 8 pixels wide.
    const CHAR = 8;
    const PADDING = 6;
    const BARE = { timestampsHidden: true, channelNamesHidden: true };
    // 20 columns of text fit in the region.
    const NARROW = box.construct(
      { x: 0, y: 0 },
      { width: PADDING * 2 + 6 + 20 * CHAR, height: 500 },
    );

    const valued = (...values: string[]): LogEntry[] =>
      values.map((value, i) => ({ ...makeEntry(i), value }));

    // Returns the character under the middle of a row, at a fractional column.
    const hitAt = (
      values: string[],
      row: number,
      column: number,
      overrides: Record<string, unknown> = BARE,
    ) => {
      const { leaf } = setup(valued(...values), NARROW, overrides);
      leaf.render();
      return leaf.hit({
        x: PADDING + column * CHAR,
        y: PADDING + (row + 0.5) * leaf.lineHeight,
      });
    };

    it("should hit the character nearest the pointer", () => {
      expect(hitAt(["abcdef"], 0, 2.4)).toEqual({ entry: 0, char: 2 });
      expect(hitAt(["abcdef"], 0, 2.6)).toEqual({ entry: 0, char: 3 });
    });

    it("should hit past the last character of a line", () => {
      expect(hitAt(["abc"], 0, 15)).toEqual({ entry: 0, char: 3 });
    });

    it("should hit a character of the prefix", () => {
      const names = { timestampsHidden: true, channelNamesHidden: false };
      // The prefix is the channel's name and three spaces.
      expect(hitAt(["abc"], 0, 1.2, names)).toEqual({ entry: 0, char: 1 });
      expect(hitAt(["abc"], 0, 5.2, names)).toEqual({ entry: 0, char: 5 });
    });

    it("should give a wide character two columns", () => {
      expect(hitAt(["日本ab"], 0, 4.2)).toEqual({ entry: 0, char: 2 });
    });

    it("should hit the characters of a wrapped row", () => {
      expect(hitAt(["a".repeat(25)], 1, 2.2)).toEqual({ entry: 0, char: 22 });
    });

    it("should hit a digit after the sign of a negative number", () => {
      expect(hitAt(["-123"], 0, 0.2)).toEqual({ entry: 0, char: 1 });
    });

    it("should hit the last row for a pointer below it", () => {
      expect(hitAt(["abc", "def"], 30, 1.2)).toEqual({ entry: 1, char: 1 });
    });

    it("should hit the start of the entry under a day row", () => {
      const dated = { timestampsHidden: false, channelNamesHidden: true };
      expect(hitAt(["abc"], 0, 4, dated)).toEqual({ entry: 0, char: 0 });
    });

    it("should hit the entries that arrived since the last render", () => {
      const { leaf, source } = setup(valued("abc", "def"), NARROW, BARE);
      leaf.render();
      source.setEntries(valued("ghi"));
      source.notify();
      const point = leaf.hit({
        x: PADDING + 1.2 * CHAR,
        y: PADDING + 1.5 * leaf.lineHeight,
      });
      expect(point).toEqual({ entry: 0, char: 1 });
    });

    it("should start a selection at the oldest line when its start is evicted", () => {
      const entries = valued("abcdef", "ghijkl", "mnopqr");
      const { leaf, source } = setup(entries, NARROW, {
        ...BARE,
        selectionStart: 0,
        selectionStartChar: 4,
        selectionEnd: 2,
        selectionEndChar: 2,
      });
      source.setEntries(entries.slice(1));
      source.notify();
      expect(leaf.state).toMatchObject({
        selectionStart: 0,
        selectionStartChar: 0,
        selectionEnd: 1,
        selectionEndChar: 2,
      });
      expect(leaf.selection().lines.map(({ text }) => text)).toEqual(["ghijkl", "mn"]);
    });

    const copied = (
      values: string[],
      selection: Record<string, number>,
      overrides: Record<string, unknown> = BARE,
    ): string[] => {
      const { leaf } = setup(valued(...values), NARROW, { ...overrides, ...selection });
      return leaf.selection().lines.map(({ text }) => text);
    };

    it("should keep the whole lines of a selection when their text changes", () => {
      const selection = {
        selectionStart: 0,
        selectionStartChar: 2,
        selectionEnd: 0,
        selectionEndChar: 4,
      };
      const { leaf, updateState } = setup(valued("abcdef"), NARROW, {
        ...BARE,
        ...selection,
      });
      updateState({ ...BARE, ...selection });
      expect(leaf.state.selectionStartChar).toBe(2);
      updateState({ ...BARE, ...selection, channelNamesHidden: false });
      expect(leaf.state).toMatchObject({
        selectionStart: 0,
        selectionEnd: 0,
        selectionStartChar: -1,
        selectionEndChar: -1,
      });
    });

    it("should copy part of a line", () => {
      const selection = {
        selectionStart: 0,
        selectionStartChar: 2,
        selectionEnd: 0,
        selectionEndChar: 4,
      };
      expect(copied(["abcdef"], selection)).toEqual(["cd"]);
    });

    it("should cut the first and last lines of a selection", () => {
      const selection = {
        selectionStart: 2,
        selectionStartChar: 2,
        selectionEnd: 0,
        selectionEndChar: 4,
      };
      expect(copied(["abcdef", "ghij", "klmnop"], selection)).toEqual([
        "ef",
        "ghij",
        "kl",
      ]);
    });

    it("should leave out a last line the selection ends at the start of", () => {
      const selection = {
        selectionStart: 0,
        selectionStartChar: 2,
        selectionEnd: 1,
        selectionEndChar: 0,
      };
      const shown = { timestampsHidden: false, channelNamesHidden: true };
      expect(copied(["abcdef", "ghij"], selection, shown)).toHaveLength(1);
      expect(copied(["abcdef", "ghij"], selection)).toEqual(["cdef"]);
    });

    it("should leave out a first line the selection starts past the end of", () => {
      const selection = {
        selectionStart: 0,
        selectionStartChar: 3,
        selectionEnd: 1,
        selectionEndChar: 2,
      };
      expect(copied(["abc", "defg"], selection)).toEqual(["de"]);
    });

    it("should keep a blank line of a whole-line selection", () => {
      expect(copied(["a", "", "b"], { selectionStart: 0, selectionEnd: 2 })).toEqual([
        "a",
        "",
        "b",
      ]);
    });

    it("should copy nothing for an empty cut", () => {
      const selection = {
        selectionStart: 0,
        selectionStartChar: 0,
        selectionEnd: 0,
        selectionEndChar: 0,
      };
      expect(copied(["abc"], selection)).toEqual([]);
    });

    it("should keep the date of a line cut only at its end", () => {
      const shown = { timestampsHidden: false, channelNamesHidden: true };
      const whole = copied(["abc"], { selectionStart: 0, selectionEnd: 0 }, shown);
      const cut = copied(
        ["abc"],
        {
          selectionStart: 0,
          selectionStartChar: 0,
          selectionEnd: 0,
          // The time takes eight characters and three spaces.
          selectionEndChar: 13,
        },
        shown,
      );
      expect(cut).toEqual([whole[0].slice(0, -1)]);
    });

    it("should draw a selection box behind the selected characters", () => {
      const { leaf, recorder } = setup(valued("abcdef", "ghij", "klmnop"), NARROW, {
        ...BARE,
        selectionStart: 0,
        selectionStartChar: 2,
        selectionEnd: 2,
        selectionEndChar: 3,
      });
      recorder.clear();
      leaf.render();
      const boxes = recorder.lower2d.calls
        .filter(({ op }) => op === "rect")
        .map(({ args }) => {
          const [x, , width] = args as number[];
          return [x, width];
        });
      expect(boxes).toEqual([
        [PADDING + 2 * CHAR, 4 * CHAR],
        [0, box.width(NARROW)],
        [PADDING, 3 * CHAR],
      ]);
    });
  });

  describe("selection", () => {
    it("should be empty when selection is negative", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: -1,
        selectionEnd: -1,
      });
      leaf.render();
      expect(selectedText(leaf)).toBe("");
      expect(leaf.selection().lines).toEqual([]);
    });

    it("should return a single selected entry", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(selectedText(leaf).length).toBeGreaterThan(0);
      expect(leaf.selection().lines).toHaveLength(1);
    });

    it("should return a range of selected entries", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 2,
        selectionEnd: 5,
      });
      leaf.render();
      expect(leaf.selection().lines).toHaveLength(4);
      expect(selectedText(leaf)).toContain("\n");
    });

    it("should clamp a select-to-end sentinel to all entries", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 0,
        selectionEnd: Number.MAX_SAFE_INTEGER,
      });
      leaf.render();
      expect(leaf.selection().lines).toHaveLength(10);
    });

    it("should handle reversed selection (end < start)", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 5,
        selectionEnd: 2,
      });
      leaf.render();
      expect(leaf.selection().lines).toHaveLength(4);
    });

    it("should include the color of a channel with a custom color", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        channels: [clientLog.channelEntryZ.parse({ channel: 1 })],
        channelColors: { 1: color.construct("#ff0000") },
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(leaf.selection().lines[0].color).not.toBe("");
    });

    it("should have an empty color when a channel has no custom color", () => {
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 0,
        selectionEnd: 0,
      });
      leaf.render();
      expect(leaf.selection().lines[0].color).toBe("");
    });
  });

  describe("selection partial", () => {
    const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
    const SELECT_ALL = { selectionStart: 0, selectionEnd: log.SELECT_ALL_END };

    it("should be true for a select-all when older values are stored", () => {
      const { leaf } = setup(entries, REGION_500, SELECT_ALL);
      expect(leaf.selection().partial).toBe(true);
    });

    it("should be true for a select-all when newer values are stored", () => {
      const { leaf, source, updateState } = setup(entries, REGION_500, SELECT_ALL);
      source.exhausted = true;
      source.live = false;
      updateState(SELECT_ALL);
      expect(leaf.selection().partial).toBe(true);
    });

    it("should be false for a select-all of a log that holds every value", () => {
      const { leaf, source, updateState } = setup(entries, REGION_500, SELECT_ALL);
      source.exhausted = true;
      updateState(SELECT_ALL);
      expect(leaf.selection().partial).toBe(false);
    });

    it("should be false for a selection that is not a select-all", () => {
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 0,
        selectionEnd: 4,
      });
      expect(leaf.selection().partial).toBe(false);
    });
  });

  describe("render with selection highlighting", () => {
    it("should not render selection when no selection is active", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: -1,
        selectionEnd: -1,
      });
      const result = leaf.render();
      expect(result).toBeTypeOf("function");
    });

    it("should render selection highlight when selection is within visible range", () => {
      const entries = Array.from({ length: 10 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {
        selectionStart: 2,
        selectionEnd: 5,
      });
      const result = leaf.render();
      expect(result).toBeTypeOf("function");
    });
  });

  describe("render scrollbar", () => {
    // The log never sits at the top left of the window, and the thumb is positioned in
    // canvas coordinates, so an offset region is the case that matters.
    const REGION_OFFSET = box.construct({ x: 20, y: 200 }, { width: 400, height: 500 });

    // Enters scrollback pinned to the bottom, then scrolls up by wheelPos.
    const scrollTo = (
      updateState: (o: Record<string, unknown>) => void,
      wheelPos: number,
    ): void => {
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      if (wheelPos !== 0) updateState({ scrolling: true, empty: false, wheelPos });
    };

    it("should not draw a thumb while the log is live", () => {
      const entries = Array.from({ length: 500 }, (_, i) => makeEntry(i));
      const { leaf, recorder } = setup(entries);
      leaf.render();
      expect(findThumb(recorder)).toBeNull();
    });

    it("should not draw a thumb when the log has no entries", () => {
      const { leaf, recorder, updateState } = setup([]);
      updateState({ scrolling: true, empty: true });
      recorder.clear();
      leaf.render();
      expect(findThumb(recorder)).toBeNull();
    });

    it("should not draw a thumb when the content barely overflows", () => {
      const { leaf, recorder, updateState } = setup(
        Array.from({ length: 33 }, (_, i) => makeEntry(i)),
      );
      scrollTo(updateState, 0);
      recorder.clear();
      leaf.render();
      // 33 lines at a 15px line height is 495px against a 500px region.
      expect(leaf.totalHeight).toBeLessThan(box.height(REGION_500));
      expect(findThumb(recorder)).toBeNull();
    });

    it("should size the thumb to the visible fraction of the content", () => {
      const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries);
      scrollTo(updateState, 0);
      recorder.clear();
      leaf.render();
      const regHeight = box.height(REGION_500);
      const thumb = findThumb(recorder);
      assert(thumb != null);
      // The day row takes one row of the view.
      const shown = (leaf.visibleLineCount - 1) / leaf.visibleLineCount;
      expect(thumb.height).toBeCloseTo(
        (regHeight / leaf.totalHeight) * regHeight * shown,
      );
    });

    it("should floor the thumb height when the content dwarfs the region", () => {
      const entries = Array.from({ length: 5000 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries);
      scrollTo(updateState, 0);
      recorder.clear();
      leaf.render();
      const regHeight = box.height(REGION_500);
      expect((regHeight / leaf.totalHeight) * regHeight).toBeLessThan(32);
      const thumb = findThumb(recorder);
      assert(thumb != null);
      expect(thumb.height).toBe(32);
    });

    it("should keep the thumb inside a region shorter than its minimum height", () => {
      const region = box.construct({ x: 0, y: 0 }, { width: 400, height: 30 });
      const entries = Array.from({ length: 5000 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries, region);
      scrollTo(updateState, 0);
      recorder.clear();
      leaf.render();
      const thumb = findThumb(recorder);
      assert(thumb != null);
      expect(thumb.height).toBeLessThanOrEqual(30);
    });

    it("should pin the thumb to the bottom of the region at the newest entry", () => {
      const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries, REGION_OFFSET);
      scrollTo(updateState, 0);
      recorder.clear();
      leaf.render();
      const thumb = findThumb(recorder);
      assert(thumb != null);
      expect(thumb.y + thumb.height).toBeCloseTo(box.bottom(REGION_OFFSET));
      expect(thumb.x + thumb.width).toBeCloseTo(box.right(REGION_OFFSET));
    });

    it("should pin the thumb to the top of the region at the oldest entry", () => {
      const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries, REGION_OFFSET);
      scrollTo(updateState, 100_000);
      recorder.clear();
      leaf.render();
      expect(leaf.scrollState.offset).toBe(leaf.visibleLineCount - 1);
      const thumb = findThumb(recorder);
      assert(thumb != null);
      expect(thumb.y).toBeCloseTo(box.top(REGION_OFFSET));
    });

    it("should keep the thumb inside the region while scrolling up", () => {
      const entries = Array.from({ length: 200 }, (_, i) => makeEntry(i));
      const { leaf, recorder, updateState } = setup(entries, REGION_OFFSET);
      updateState({ scrolling: false, empty: false });
      updateState({ scrolling: true, empty: false, wheelPos: 0 });
      for (let wheelPos = 100; wheelPos <= 5000; wheelPos += 100) {
        updateState({ scrolling: true, empty: false, wheelPos });
        recorder.clear();
        leaf.render();
        const thumb = findThumb(recorder);
        assert(thumb != null);
        expect(thumb.y).toBeGreaterThanOrEqual(box.top(REGION_OFFSET));
        expect(thumb.y + thumb.height).toBeLessThanOrEqual(box.bottom(REGION_OFFSET));
      }
    });
  });

  describe("multi-channel entries", () => {
    it("should handle entries from multiple channels", () => {
      const entries = [
        makeEntry(0, 1),
        makeEntry(1, 2),
        makeEntry(2, 1),
        makeEntry(3, 3),
      ];
      const { leaf } = setup(entries, REGION_500, {
        channelNamesHidden: false,
        channels: [
          clientLog.channelEntryZ.parse({ channel: 1 }),
          clientLog.channelEntryZ.parse({ channel: 2 }),
          clientLog.channelEntryZ.parse({ channel: 3 }),
        ],
        channelNames: { "1": "Temperature", "2": "Pressure", "3": "Humidity" },
        selectionStart: 0,
        selectionEnd: 3,
      });
      leaf.render();
      expect(leaf.selection().lines).toHaveLength(4);
      expect(selectedText(leaf)).toContain("Temperature");
      expect(selectedText(leaf)).toContain("Pressure");
      expect(selectedText(leaf)).toContain("Humidity");
    });

    it("should apply the resolved color of each channel", () => {
      const entries = [makeEntry(0, 1), makeEntry(1, 2)];
      const { leaf } = setup(entries, REGION_500, {
        channels: [
          clientLog.channelEntryZ.parse({ channel: 1 }),
          clientLog.channelEntryZ.parse({ channel: 2 }),
        ],
        channelColors: { 1: color.construct("#ff0000"), 2: color.construct("#00ff00") },
        selectionStart: 0,
        selectionEnd: 1,
      });
      leaf.render();
      expect(leaf.selection().lines[0].color).not.toBe("");
      expect(leaf.selection().lines[1].color).not.toBe("");
      expect(leaf.selection().lines[0].color).not.toBe(leaf.selection().lines[1].color);
    });
  });

  describe("theme handling", () => {
    it("should work with light theme", () => {
      const lightTheme = theme.themeZ.parse(theme.SYNNAX_LIGHT);
      const entries = Array.from({ length: 5 }, (_, i) => makeEntry(i));
      const { leaf } = setup(entries, REGION_500, {}, lightTheme);
      expect(leaf.lineHeight).toBeGreaterThan(0);
      expect(leaf.entries).toHaveLength(5);
    });
  });

  describe("afterDelete", () => {
    it("should clean up telem", () => {
      const { h, source } = setup([makeEntry(0)]);
      const cleanupSpy = vi.spyOn(source, "cleanup");
      h.unmount();
      expect(cleanupSpy).toHaveBeenCalled();
    });

    it("should erase the last drawn region, and draw no render left pending", () => {
      vi.useFakeTimers({ toFake: ["requestAnimationFrame"] });
      const { h, recorder } = setup([makeEntry(0)]);
      const loop = new render.Loop({ handleError: vi.fn() });
      recorder.loop.set = (req) => loop.set(req);
      h.setState((s) => ({ ...s }));
      vi.advanceTimersToNextFrame();
      h.setState((s) => ({ ...s, region: box.translate(s.region, "x", 100) }));
      recorder.clear();
      h.unmount();
      vi.advanceTimersToNextFrame();
      vi.useRealTimers();
      expect(recorder.eraseCalls.map(({ region }) => region)).toEqual([REGION_500]);
      expect(recorder.lower2d.calls).toEqual([]);
    });
  });
});

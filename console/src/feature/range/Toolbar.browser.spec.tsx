// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, label, panel, project, ranger, type Synnax } from "@synnaxlabs/client";
import {
  createTestClient,
  failRequests,
  holdRequests,
  holdResponses,
} from "@synnaxlabs/client/testutil";
import { Unreachable } from "@synnaxlabs/freighter";
import { List } from "@synnaxlabs/lyra/list";
import { scrollGaps } from "@synnaxlabs/lyra/styletest";
import { color as xcolor, sleep, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished } from "vitest";
import { userEvent } from "vitest/browser";

import { renderLinePlot } from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import { Range } from "@/feature/range";
import type { Analytics } from "@/platform/analytics";
import { createTestSink, wrapWithSink } from "@/platform/analytics/testutil";
import { Modals } from "@/platform/modals";
import { createTestRange, createTestRangeName } from "@/platform/range/testutil";
import { Session } from "@/session";
import {
  centerOf,
  createConsoleWrapper,
  createTestClientWithGrants,
  expectNear,
  getCaret,
  type Grants,
  guideLineOf,
  guideLinesShown,
  HaulProvider,
  openContextMenu,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
  textLeftOf,
} from "@/testutil";

const client = createTestClient();
// A separate client reads what the Core saved, not the rendering client's cache.
const reader = createTestClient();

const renderToolbar = async ({
  favorites = [],
  as = client,
  analytics,
}: { favorites?: ranger.Range[]; as?: Synnax; analytics?: Analytics.Sink } = {}) => {
  const { wrapper: base, store } = await createConsoleWrapper({ client: as });
  const wrapper = analytics == null ? base : wrapWithSink(base, analytics);
  await selectTestProject(store, client);
  favorites.forEach(({ key }) =>
    store.dispatch(Session.Range.add({ variant: "persisted", key })),
  );
  const content = (
    <HaulProvider>
      {Range.TOOLBAR.content}
      <Modals.Stack />
    </HaulProvider>
  );
  const { unmount } = render(content, { wrapper });
  const remount = () => {
    unmount();
    render(content, { wrapper });
  };
  return { store, remount };
};

const createRange = async (
  name: string,
  timeRange: TimeRange,
  parent?: ranger.Key,
): Promise<ranger.Range> => await createTestRange(client, { name, timeRange, parent });

/** Creates a range that started `since` ago and has no end. */
const createRunning = async (
  name: string,
  {
    parent,
    since = TimeSpan.seconds(1),
  }: { parent?: ranger.Key; since?: TimeSpan } = {},
): Promise<ranger.Range> =>
  await createRange(
    name,
    new TimeRange(TimeStamp.now().sub(since), TimeStamp.MAX),
    parent,
  );

const endRange = async (r: ranger.Range, end: TimeStamp): Promise<void> => {
  const value = { start: r.timeRange.start.valueOf(), end: end.valueOf() };
  expect(
    await client.ranges.dispatch(r.key, ranger.set({ path: ["timeRange"], value })),
  ).toBe(true);
};

/** Reads the one range with this name from the Core. */
const readRange = async (name: string): Promise<ranger.Range> => {
  const found = await reader.ranges.retrieve([name]);
  if (found.length !== 1) throw new Error(`${found.length} ranges named ${name}`);
  return found[0];
};

// The groups hold hundreds of lines on a shared Core. Role queries over them are slow
// enough to starve the toolbar's reads, so the specs find groups and lines by label.
const groupOf = (title: string): HTMLElement =>
  screen.getByLabelText(title, { selector: "section" });

/** Running shows only while a range runs, so its group can be absent. */
const queryLine = (title: string, name: string): HTMLElement | null => {
  const group = screen.queryByLabelText(title, { selector: "section" });
  return group == null
    ? null
    : within(group).queryByLabelText(name, { selector: '[role="listitem"]' });
};

const queryShowMore = (title: string): HTMLElement | null => {
  const group = screen.queryByLabelText(title, { selector: "section" });
  return group == null
    ? null
    : within(group).queryByText("Show more", { selector: "button" });
};

// The toolbar's first fetch can outlast the default 1 s wait on a busy runner.
const waitForLine = async (title: string, name: string): Promise<HTMLElement> =>
  await waitFor(
    () => {
      const line = queryLine(title, name);
      if (line == null) throw new Error(`${title} has no line named ${name}`);
      return line;
    },
    { timeout: 10_000 },
  );

/** Clicks Show more until the line loads, since other specs can fill the first page. */
const findLine = async (title: string, name: string): Promise<HTMLElement> =>
  await waitFor(
    () => {
      const line = queryLine(title, name);
      if (line != null) return line;
      const more = queryShowMore(title);
      if (more != null) fireEvent.click(more);
      throw new Error(`${title} has no line named ${name}`);
    },
    { timeout: 10_000 },
  );

const draftInput = async (): Promise<HTMLInputElement> =>
  await screen.findByLabelText<HTMLInputElement>("Range name");

const typeDraft = async (name: string): Promise<void> => {
  const input = await draftInput();
  fireEvent.change(input, { target: { value: name } });
  fireEvent.keyDown(input, { key: "Enter" });
};

const isRunning = (r: ranger.Range): boolean => r.timeRange.end.equals(TimeStamp.MAX);

const expectBefore = (first: HTMLElement, second: HTMLElement): void =>
  expect(
    first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();

/**
 * Holds the answers to the toolbar's list reads for an instant at or after from, until
 * release. instants returns how many distinct instants the held reads ask for. A list
 * reads its instant again when a parallel spec deletes one of its ranges, and that read
 * adds no instant. The reads of the next range to start or end ask for one range, so
 * they go through.
 */
const holdListReads = (from: TimeStamp) => {
  const instants = new Set<bigint>();
  const { release } = holdResponses(client, (target, req) => {
    if (target !== "/range/retrieve") return false;
    const { limit, where } = ranger.retrieveRequestZ.parse(req);
    const at = (where?.overlaps ?? where?.not?.overlaps)?.start;
    if ((limit ?? 0) <= 1 || at == null || at.before(from)) return false;
    instants.add(at.valueOf());
    return true;
  });
  return { release, instants: () => instants.size };
};

const expectFocusedRange = async (store: TestStore, key: string): Promise<void> => {
  const tab = await resolveFocusedTab(store, client);
  if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
  expect(tab.resource).toEqual(ranger.resourceID(key));
};

describe("range/Toolbar", () => {
  describe("groups", () => {
    it("should list a running range in Running with its elapsed time", async () => {
      const rng = await createRunning(uniqueName("running"), {
        since: TimeSpan.seconds(65),
      });
      await renderToolbar();
      const line = await findLine("Running", rng.name);
      expect(line.textContent).toMatch(/1m \d\ds/);
    });

    it("should show a running range behind a page of newer ones after Show more, and keep the pages as others start", async () => {
      const oldest = await createRunning(uniqueName("oldest"), {
        since: TimeSpan.minutes(5),
      });
      const newer = await client.ranges.create(
        Array.from({ length: 120 }, () => ({
          name: uniqueName("newer"),
          timeRange: new TimeRange(TimeStamp.now().sub(TimeSpan.SECOND), TimeStamp.MAX),
        })),
      );
      onTestFinished(async () => await client.ranges.delete(newer.map((r) => r.key)));
      await renderToolbar();
      await waitFor(() => expect(queryShowMore("Running")).not.toBeNull(), {
        timeout: 10_000,
      });
      expect(queryLine("Running", oldest.name)).toBeNull();
      expect(within(groupOf("Running")).getByText(/^\d+\+$/)).toBeTruthy();
      expect(await findLine("Running", oldest.name)).toBeTruthy();
      // A range that starts later joins Running only through the read for its start.
      const starting = await createRange(
        uniqueName("starting"),
        new TimeRange(TimeStamp.now().add(TimeSpan.SECOND), TimeStamp.MAX),
      );
      await waitForLine("Running", starting.name);
      // Both lists read for the new start at once, and a busy list shows held keys.
      const list = groupOf("Running").closest<HTMLElement>('[role="list"]');
      await waitFor(() => expect(list?.getAttribute("aria-busy")).toBe("false"), {
        timeout: 10_000,
      });
      // Other specs can push this range past the loaded pages, so the count checks that
      // the pages stayed.
      const count = within(groupOf("Running")).getByText(/^\d+\+?$/).textContent ?? "";
      expect(parseInt(count, 10)).toBeGreaterThan(100);
    });

    it("should read a later start or end only after the reads in flight land", async () => {
      const first = await createRunning(uniqueName("first"));
      const second = await createRunning(uniqueName("second"));
      await renderToolbar();
      await findLine("Running", first.name);
      await findLine("Running", second.name);
      const list = groupOf("Running").closest<HTMLElement>('[role="list"]');
      await waitFor(() => expect(list?.getAttribute("aria-busy")).toBe("false"), {
        timeout: 10_000,
      });
      const firstEnd = TimeStamp.now().add(TimeSpan.milliseconds(300));
      const secondEnd = firstEnd.add(TimeSpan.milliseconds(300));
      const reads = holdListReads(firstEnd);
      await endRange(first, firstEnd);
      await endRange(second, secondEnd);
      // The first end reads the lists, and the second end comes while they read.
      await waitFor(() => expect(reads.instants()).toBe(1), { timeout: 10_000 });
      await sleep.sleep(
        new TimeRange(TimeStamp.now(), secondEnd).span.add(TimeSpan.SECOND),
      );
      expect(reads.instants()).toBe(1);
      reads.release();
      await waitForLine("Recent", second.name);
      expect(queryLine("Recent", first.name)).not.toBeNull();
    });

    it("should move ranges from Running to Recent as they end, newest end first", async () => {
      const first = await createRunning(uniqueName("first"));
      const second = await createRunning(uniqueName("second"));
      await renderToolbar();
      await findLine("Running", first.name);
      await findLine("Running", second.name);
      // An end set at creation can pass before the toolbar's first fetch lands.
      await endRange(first, TimeStamp.now().add(TimeSpan.milliseconds(500)));
      await endRange(second, TimeStamp.now().add(TimeSpan.SECOND));
      const firstLine = await waitForLine("Recent", first.name);
      const secondLine = await waitForLine("Recent", second.name);
      expectBefore(secondLine, firstLine);
      expect(queryLine("Running", first.name)).toBeNull();
      expect(queryLine("Running", second.name)).toBeNull();
    });

    it("should list favorites in star order and show a hint with none", async () => {
      const a = await createRange(
        uniqueName("a"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const b = await createRange(
        uniqueName("b"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const { store } = await renderToolbar();
      expect(await screen.findByText("Star a range to add it here")).toBeTruthy();
      store.dispatch(Session.Range.add({ variant: "persisted", key: b.key }));
      store.dispatch(Session.Range.add({ variant: "persisted", key: a.key }));
      expectBefore(
        await findLine("Favorites", b.name),
        await findLine("Favorites", a.name),
      );
      expect(screen.queryByText("Star a range to add it here")).toBeNull();
    });

    it("should say why the lists are empty while the Core is down, and list the ranges once it is back", async () => {
      const rng = await createRange(
        uniqueName("known"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const viewer = createTestClient();
      const core = { down: true };
      failRequests(
        viewer,
        (target) => core.down && target === "/range/retrieve",
        new Unreachable({ message: "Cannot reach Core" }),
      );
      const { remount } = await renderToolbar({ as: viewer, favorites: [rng] });
      const recent = within(groupOf("Recent"));
      expect(await recent.findByText("Failed to retrieve ranges")).toBeTruthy();
      expect(recent.getByText("Cannot reach Core")).toBeTruthy();
      expect(screen.queryByText("Star a range to add it here")).toBeNull();
      core.down = false;
      remount();
      await waitForLine("Favorites", rng.name);
      expect(screen.queryByText("Failed to retrieve ranges")).toBeNull();
    });

    it("should show no start for a favorite with no start", async () => {
      const rng = await createRange(
        uniqueName("unscheduled"),
        new TimeRange(TimeStamp.MAX, TimeStamp.MAX),
      );
      await renderToolbar({ favorites: [rng] });
      const line = await findLine("Favorites", rng.name);
      expect(line.textContent.replace(rng.name, "")).not.toContain("2262");
    });

    it("should show a finished phase of a running run in Recent, then nest it once the run ends", async () => {
      const run = await createRunning(uniqueName("run"), {
        since: TimeSpan.seconds(10),
      });
      const phase = await createRange(
        uniqueName("phase"),
        new TimeRange(
          TimeStamp.now().sub(TimeSpan.seconds(5)),
          TimeStamp.now().add(TimeSpan.SECOND),
        ),
        run.key,
      );
      await renderToolbar();
      const finished = await waitForLine("Recent", phase.name);
      expect(within(finished).getByText(run.name)).toBeTruthy();
      // "should stop a running range" covers Stop, so the run ends through the client.
      expect(
        await client.ranges.dispatch(
          run.key,
          ranger.set({
            path: ["timeRange"],
            value: new TimeRange(run.timeRange.start, TimeStamp.now()).numeric,
          }),
        ),
      ).toBe(true);
      const ended = await findLine("Recent", run.name);
      await waitFor(() => expect(queryLine("Recent", phase.name)).toBeNull());
      fireEvent.click(within(ended).getByRole("button", { name: "Expand" }));
      expect(await findLine("Recent", phase.name)).toBeTruthy();
    });

    it("should line up a heading with its lines, and a guide line with its caret", async () => {
      const now = TimeStamp.now();
      const ended = new TimeRange(now.sub(TimeSpan.seconds(5)), now);
      const parent = await createRange(uniqueName("parent"), ended);
      const child = await createRange(uniqueName("child"), ended, parent.key);
      await renderToolbar();
      const line = await findLine("Recent", parent.name);
      const title = within(groupOf("Recent")).getByText("Recent");
      const caret = centerOf(getCaret(line));
      expectNear(centerOf(getCaret(title)), caret);
      expectNear(textLeftOf(title), textLeftOf(within(line).getByText(parent.name)));
      fireEvent.click(within(line).getByRole("button", { name: "Expand" }));
      const childLine = await findLine("Recent", child.name);
      expectNear(guideLineOf(childLine), caret);
      expect(guideLinesShown(childLine)).toBe(false);
      await userEvent.hover(childLine);
      expect(guideLinesShown(childLine)).toBe(true);
    });

    it("should keep a collapsed group collapsed after a remount", async () => {
      const { remount } = await renderToolbar();
      const header = async (): Promise<HTMLElement> =>
        await screen.findByRole("button", { name: "Recent" });
      fireEvent.click(await header());
      await waitFor(async () =>
        expect((await header()).getAttribute("aria-expanded")).toBe("false"),
      );
      remount();
      expect((await header()).getAttribute("aria-expanded")).toBe("false");
    });
  });

  describe("start", () => {
    it("should start a range at the click time on Enter", async () => {
      const name = createTestRangeName(client, "started");
      await renderToolbar();
      const before = TimeStamp.now();
      fireEvent.click(await screen.findByRole("button", { name: "Start range" }));
      const after = TimeStamp.now();
      await typeDraft(name);
      const rng = await waitFor(async () => await readRange(name));
      expect(isRunning(rng)).toBe(true);
      expect(rng.timeRange.start.beforeEq(after)).toBe(true);
      expect(rng.timeRange.start.afterEq(before)).toBe(true);
      expect(await findLine("Running", name)).toBeTruthy();
    });

    it("should report a started range to analytics", async () => {
      const analytics = createTestSink();
      await renderToolbar({ analytics });
      fireEvent.click(await screen.findByRole("button", { name: "Start range" }));
      await typeDraft(createTestRangeName(client, "reported"));
      await waitFor(() =>
        expect(analytics.capture).toHaveBeenCalledWith("range_created", {}),
      );
    });

    it("should close the draft and start nothing on Escape", async () => {
      const name = uniqueName("canceled");
      await renderToolbar();
      fireEvent.click(await screen.findByRole("button", { name: "Start range" }));
      const input = await draftInput();
      fireEvent.change(input, { target: { value: name } });
      fireEvent.keyDown(input, { key: "Escape" });
      await waitFor(() => expect(screen.queryByLabelText("Range name")).toBeNull());
      expect(await reader.ranges.retrieve([name])).toEqual([]);
    });

    it("should start a child range under the range", async () => {
      const parent = await createRunning(uniqueName("parent"));
      const name = uniqueName("child");
      await renderToolbar();
      const line = await findLine("Running", parent.name);
      fireEvent.click(
        await within(line).findByRole("button", { name: "Start child range" }),
      );
      await typeDraft(name);
      const child = await waitFor(async () => await readRange(name));
      expect(child.parent).toBe(parent.key);
      expect(isRunning(child)).toBe(true);
    });

    it("should start a child range from the menu of a running range", async () => {
      const parent = await createRunning(uniqueName("parent"));
      const name = uniqueName("child");
      await renderToolbar();
      const line = await findLine("Running", parent.name);
      await openContextMenu(() => line);
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Start child range" }),
      );
      await typeDraft(name);
      const child = await waitFor(async () => await readRange(name));
      expect(child.parent).toBe(parent.key);
    });

    it("should create the child of an ended range with the time of its parent", async () => {
      const rng = await createRange(
        uniqueName("ended"),
        new TimeRange(TimeStamp.now().sub(TimeSpan.minutes(2)), TimeStamp.now()),
      );
      await renderToolbar({ favorites: [rng] });
      const line = await findLine("Favorites", rng.name);
      await openContextMenu(() => line);
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Start child range" }),
      );
      const name = createTestRangeName(client, "child");
      fireEvent.change(await screen.findByLabelText("Range name"), {
        target: { value: name },
      });
      fireEvent.click(await screen.findByRole("button", { name: "Create" }));
      const child = await waitFor(async () => await readRange(name));
      expect(child.parent).toBe(rng.key);
      expect(child.timeRange).toEqual(rng.timeRange);
    });

    it("should open a collapsed Running group to show the draft", async () => {
      const { store } = await renderToolbar();
      store.dispatch(
        Session.Range.setGroupCollapsed({ group: "running", collapsed: true }),
      );
      fireEvent.click(await screen.findByRole("button", { name: "Start range" }));
      expect(await draftInput()).toBeTruthy();
    });
  });

  describe("next", () => {
    it("should stop a range and start the next one with the suggested name", async () => {
      const token = uniqueName("run");
      const campaign = await createRunning(uniqueName("campaign"));
      const run = await createRunning(`${token} 7`, { parent: campaign.key });
      await renderToolbar();
      const line = await findLine("Running", run.name);
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      const input = await draftInput();
      await waitFor(() => expect(input.value).toBe(`${token} 8`));
      fireEvent.keyDown(input, { key: "Enter" });
      const next = await waitFor(async () => await readRange(`${token} 8`));
      const stopped = await waitFor(async () => {
        const r = await readRange(run.name);
        expect(isRunning(r)).toBe(false);
        return r;
      });
      expect(next.parent).toBe(campaign.key);
      expect(isRunning(next)).toBe(true);
      expect(stopped.timeRange.end.valueOf()).toBe(next.timeRange.start.valueOf());
    });

    it("should stop the running ranges below the range too", async () => {
      const campaign = await createRunning(uniqueName("campaign"));
      const run = await createRunning(uniqueName("run"), { parent: campaign.key });
      const phase = await createRunning(uniqueName("phase"), { parent: run.key });
      const name = uniqueName("next");
      await renderToolbar();
      const line = await findLine("Running", run.name);
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      await typeDraft(name);
      const next = await waitFor(async () => await readRange(name));
      await waitFor(async () => {
        const [r, p] = await Promise.all([readRange(run.name), readRange(phase.name)]);
        expect(r.timeRange.end.valueOf()).toBe(next.timeRange.start.valueOf());
        expect(p.timeRange.end.valueOf()).toBe(next.timeRange.start.valueOf());
      });
    });

    /** Creates a running run under a running campaign and shows it in Running. */
    const renderRun = async (name = uniqueName("run")) => {
      const campaign = await createRunning(uniqueName("campaign"));
      const run = await createRunning(name, { parent: campaign.key });
      await renderToolbar();
      return { campaign, run, line: await findLine("Running", run.name) };
    };

    it("should start the next range from the menu", async () => {
      const { campaign, run, line } = await renderRun();
      const name = uniqueName("next");
      await openContextMenu(() => line);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Next" }));
      await typeDraft(name);
      const next = await waitFor(async () => await readRange(name));
      expect(next.parent).toBe(campaign.key);
      await waitFor(async () =>
        expect((await readRange(run.name)).timeRange.end.valueOf()).toBe(
          next.timeRange.start.valueOf(),
        ),
      );
    });

    it("should leave the range running when Escape closes the draft", async () => {
      const { run, line } = await renderRun();
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      fireEvent.keyDown(await draftInput(), { key: "Escape" });
      await waitFor(() => expect(screen.queryByLabelText("Range name")).toBeNull());
      expect(isRunning(await readRange(run.name))).toBe(true);
    });

    it("should close the draft when its range stops", async () => {
      const { line } = await renderRun();
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      await draftInput();
      fireEvent.click(within(line).getByRole("button", { name: "Stop" }));
      await waitFor(() => expect(screen.queryByLabelText("Range name")).toBeNull(), {
        timeout: 5_000,
      });
    });

    it("should leave the range running when the next one fails to start", async () => {
      const campaign = await createRunning(uniqueName("campaign"));
      const run = await createRunning(uniqueName("run"), { parent: campaign.key });
      const subject = await createTestClientWithGrants(client, {
        create: [ranger.TYPE_RESOURCE_ID],
        update: [ranger.TYPE_RESOURCE_ID],
        retrieve: [
          ranger.TYPE_RESOURCE_ID,
          label.TYPE_RESOURCE_ID,
          project.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
      });
      await renderToolbar({ as: subject });
      const line = await findLine("Running", run.name);
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      const input = await draftInput();
      const { role } = await subject.users.current.retrieve();
      const policies = await client.access.policies.retrieve({
        where: { roles: [role] },
      });
      await client.access.policies.delete(
        policies.filter((p) => p.actions.includes("create")).map((p) => p.key),
      );
      const name = uniqueName("refused");
      fireEvent.change(input, { target: { value: name } });
      fireEvent.keyDown(input, { key: "Enter" });
      // Long enough for the refused create to answer and for any stop to land.
      await sleep.sleep(TimeSpan.milliseconds(500));
      expect(await reader.ranges.retrieve([name])).toEqual([]);
      expect(isRunning(await readRange(run.name))).toBe(true);
    });

    it("should keep a newer draft when an earlier suggestion answers late", async () => {
      const token = uniqueName("run");
      const { line } = await renderRun(`${token} 7`);
      fireEvent.click(
        await within(line).findByRole("button", { name: "Stop and start next" }),
      );
      fireEvent.click(screen.getByRole("button", { name: "Start range" }));
      const input = await draftInput();
      // Long enough for the suggestion of the first draft to answer.
      await sleep.sleep(TimeSpan.milliseconds(500));
      expect(input.value).toBe("");
      expect(screen.getByLabelText<HTMLInputElement>("Range name")).toBe(input);
    });
  });

  describe("line", () => {
    it("should repaint a line when its named color changes", async () => {
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#123456",
      });
      const rng = await createTestRange(client, {
        name: uniqueName("paint"),
        color: { type: "named", key: named.key },
      });
      await renderToolbar({ favorites: [rng] });
      const line = await findLine("Favorites", rng.name);
      const painted = () => line.style.getPropertyValue("--console-range-color");
      await waitFor(() => expect(painted()).toBe("#123456"));
      await client.colors.dispatch(named.key, [
        color.set({ path: ["light"], value: xcolor.construct("#654321") }),
      ]);
      await waitFor(() => expect(painted()).toBe("#654321"));
    });

    it("should stop a running range", async () => {
      const rng = await createRunning(uniqueName("stop"));
      await renderToolbar();
      const line = await findLine("Running", rng.name);
      fireEvent.click(await within(line).findByRole("button", { name: "Stop" }));
      await waitFor(async () =>
        expect(isRunning(await readRange(rng.name))).toBe(false),
      );
      await findLine("Recent", rng.name);
    });

    it("should keep a stopped range in Recent when the lists read before the Core applies the stop", async () => {
      const rng = await createRunning(uniqueName("stop"));
      await renderToolbar();
      const line = await findLine("Running", rng.name);
      const dispatch = holdRequests(client, "/range/dispatch");
      fireEvent.click(await within(line).findByRole("button", { name: "Stop" }));
      await waitForLine("Recent", rng.name);
      const list = groupOf("Recent").closest<HTMLElement>('[role="list"]');
      await waitFor(() => expect(list?.getAttribute("aria-busy")).toBe("false"), {
        timeout: 10_000,
      });
      expect(queryLine("Recent", rng.name)).not.toBeNull();
      dispatch.release();
      await waitFor(async () =>
        expect(isRunning(await readRange(rng.name))).toBe(false),
      );
      expect(queryLine("Recent", rng.name)).not.toBeNull();
    });

    it("should remove a favorite with its star", async () => {
      const rng = await createRange(
        uniqueName("star"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const { store } = await renderToolbar({ favorites: [rng] });
      const line = await findLine("Favorites", rng.name);
      fireEvent.click(within(line).getByRole("checkbox", { name: "Favorite" }));
      await waitFor(() => expect(queryLine("Favorites", rng.name)).toBeNull());
      expect(store.getState()[Session.Range.SLICE_NAME].ranges).toEqual([]);
    });

    it("should rename the line that the menu opened over", async () => {
      const rng = await createRunning(uniqueName("rename"));
      await renderToolbar({ favorites: [rng] });
      await findLine("Running", rng.name);
      const line = await findLine("Favorites", rng.name);
      await openContextMenu(() => line);
      fireEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));
      const nameOf = (el: HTMLElement): HTMLElement | null =>
        el.querySelector(`[id="${List.itemNameID(rng.key)}"]`);
      await waitFor(() =>
        expect(nameOf(line)?.getAttribute("contenteditable")).toBe("true"),
      );
      const running = await findLine("Running", rng.name);
      expect(nameOf(running)?.getAttribute("contenteditable")).not.toBe("true");
    });

    it("should open the overview of the range on a click", async () => {
      const rng = await createRange(
        uniqueName("open"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const { store } = await renderToolbar({ favorites: [rng] });
      fireEvent.click(await findLine("Favorites", rng.name));
      await expectFocusedRange(store, rng.key);
    });
  });

  it("should keep the place of its ranges when it starts to scroll", async () => {
    const rng = await createRunning(uniqueName("scroll"));
    await renderToolbar({ favorites: [rng] });
    const line = await waitForLine("Favorites", rng.name);
    const frame = line.closest(".console-range-toolbar__frame");
    const header = groupOf("Favorites").querySelector(
      ".console-range-toolbar__group-header",
    );
    assert(frame instanceof HTMLElement && header != null);
    const top = screen.getByRole("group", { name: "Top level" });
    for (const el of [header, line, top]) {
      const { fits, scrolls } = scrollGaps(el, frame);
      expect(scrolls).toEqual(fits);
      expect(fits.right).toBe(fits.left);
    }
  });

  describe("header", () => {
    it("should open the create form from Create past range", async () => {
      await renderToolbar();
      fireEvent.click(await screen.findByRole("button", { name: "Create past range" }));
      expect(await screen.findByRole("button", { name: "Create" })).toBeTruthy();
    });

    it("should open the range explorer", async () => {
      const { store } = await renderToolbar();
      fireEvent.click(
        await screen.findByRole("button", { name: "Open range explorer" }),
      );
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "view") throw new Error("focused tab is not a view");
      expect(tab.type).toBe(Range.Explorer.TAB_TYPE);
    });
  });

  describe("unfavorite all", () => {
    it("should unfavorite every range on click and keep them on the Core", async () => {
      const span = TimeStamp.now().spanRange(TimeSpan.seconds(10));
      const first = await createRange(uniqueName("unfavorite"), span);
      const second = await createRange(uniqueName("unfavorite"), span);
      const { store } = await renderToolbar({ favorites: [first, second] });
      fireEvent.click(await screen.findByRole("button", { name: "Clear" }));
      await waitFor(() =>
        expect(store.getState()[Session.Range.SLICE_NAME].ranges).toEqual([]),
      );
      expect((await reader.ranges.retrieve(first.key)).name).toBe(first.name);
    });

    it("should clear the favorites of deleted ranges too", async () => {
      const span = TimeStamp.now().spanRange(TimeSpan.seconds(10));
      const kept = await createRange(uniqueName("unfavorite"), span);
      const deleted = await createRange(uniqueName("unfavorite"), span);
      await client.ranges.delete(deleted.key);
      const { store } = await renderToolbar({ favorites: [kept, deleted] });
      await findLine("Favorites", kept.name);
      fireEvent.click(screen.getByRole("button", { name: "Clear" }));
      await waitFor(() =>
        expect(store.getState()[Session.Range.SLICE_NAME].ranges).toEqual([]),
      );
    });

    it("should hide the action when no range is favorited", async () => {
      await renderToolbar();
      await screen.findByText("Star a range to add it here");
      expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
    });
  });

  describe("drag", () => {
    it("should picture a dragged line as its range", async () => {
      const rng = await createRange(
        uniqueName("picture"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      await renderToolbar({ favorites: [rng] });
      fireEvent.dragStart(await findLine("Favorites", rng.name), {
        dataTransfer: new DataTransfer(),
      });
      const preview = document.querySelector(".lyra-haul__layer .lyra-haul-preview");
      expect(preview?.querySelector(".lyra-haul-preview__name")?.textContent).toBe(
        rng.name,
      );
      expect(preview?.querySelector(".lyra-icon--range")).toBeInstanceOf(Element);
    });

    it("should fill a dragged line's picture with its named color", async () => {
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#123456",
      });
      const rng = await createTestRange(client, {
        name: uniqueName("picture"),
        color: { type: "named", key: named.key },
      });
      await renderToolbar({ favorites: [rng] });
      const line = await findLine("Favorites", rng.name);
      // The named colors can load after the range, so each try starts a new drag.
      await expect
        .poll(() => {
          fireEvent.dragStart(line, { dataTransfer: new DataTransfer() });
          const tile = document.querySelector<HTMLElement>(
            ".lyra-haul__layer .lyra-haul-preview__tile",
          );
          const background = tile?.style.background;
          fireEvent.dragEnd(line, { dataTransfer: new DataTransfer() });
          return background;
        })
        .toBe("rgb(18, 52, 86)");
    });

    it("should make a range dropped on another line its child", async () => {
      const span = TimeStamp.now().spanRange(TimeSpan.seconds(10));
      const child = await createRange(uniqueName("child"), span);
      const parent = await createRange(uniqueName("parent"), span);
      await renderToolbar({ favorites: [child, parent] });
      const target = await findLine("Favorites", parent.name);
      fireEvent.dragStart(await findLine("Favorites", child.name), {
        dataTransfer: new DataTransfer(),
      });
      await waitFor(() => expect(target.hasAttribute("data-droppable")).toBe(true));
      fireEvent.drop(target, { dataTransfer: new DataTransfer() });
      await waitFor(async () =>
        expect((await readRange(child.name)).parent).toBe(parent.key),
      );
    });

    it("should move a range dropped below the lines to the top level", async () => {
      const span = TimeStamp.now().spanRange(TimeSpan.seconds(10));
      const parent = await createRange(uniqueName("parent"), span);
      const child = await createRange(uniqueName("child"), span, parent.key);
      await renderToolbar({ favorites: [child] });
      fireEvent.dragStart(await findLine("Favorites", child.name), {
        dataTransfer: new DataTransfer(),
      });
      const top = screen.getByRole("group", { name: "Top level" });
      await waitFor(() => expect(top.hasAttribute("data-droppable")).toBe(true));
      fireEvent.drop(top, { dataTransfer: new DataTransfer() });
      await waitFor(async () =>
        expect((await readRange(child.name)).parent).toBeUndefined(),
      );
    });

    it("should add a range dropped on the range picker of a line plot", async () => {
      const rng = await createRange(
        uniqueName("drag"),
        TimeStamp.now().spanRange(TimeSpan.seconds(10)),
      );
      const { key } = await renderLinePlot(
        () => (
          <HaulProvider>
            <Toolbar />
            {Range.TOOLBAR.content}
          </HaulProvider>
        ),
        {
          preloadedState: () => ({
            [Session.Range.SLICE_NAME]: {
              ...Session.Range.ZERO_SLICE_STATE,
              ranges: [{ variant: "persisted", key: rng.key }],
            },
          }),
        },
      );
      fireEvent.dragStart(await findLine("Favorites", rng.name), {
        dataTransfer: new DataTransfer(),
      });
      fireEvent.drop(await screen.findByLabelText("Ranges"), {
        dataTransfer: new DataTransfer(),
      });
      await waitFor(async () =>
        expect((await reader.linePlots.retrieve(key)).ranges).toContainEqual(
          expect.objectContaining({ variant: "key", key: rng.key }),
        ),
      );
    });
  });

  describe("permissions", () => {
    const createSubject = async (grants: Grants): Promise<Synnax> =>
      await createTestClientWithGrants(client, {
        ...grants,
        retrieve: [
          ranger.TYPE_RESOURCE_ID,
          label.TYPE_RESOURCE_ID,
          project.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
      });

    const renderRun = async (grants: Grants): Promise<HTMLElement> => {
      const campaign = await createRunning(uniqueName("campaign"));
      const run = await createRunning(uniqueName("run"), { parent: campaign.key });
      await renderToolbar({ as: await createSubject(grants) });
      // The same policy read answers every grant, so the explorer button shows that it
      // landed.
      await screen.findByRole("button", { name: "Open range explorer" });
      return await findLine("Running", run.name);
    };

    const WRITES = ["Start child range", "Stop and start next", "Stop"];

    it("should hide the range writes from a user with no range grants", async () => {
      const line = await renderRun({});
      for (const name of WRITES)
        expect(within(line).queryByRole("button", { name })).toBeNull();
      expect(screen.queryByRole("button", { name: "Start range" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Create past range" })).toBeNull();
    });

    it("should show the range writes to a user granted them", async () => {
      const line = await renderRun({
        create: [ranger.TYPE_RESOURCE_ID],
        update: [ranger.TYPE_RESOURCE_ID],
      });
      for (const name of WRITES)
        expect(within(line).getByRole("button", { name })).toBeTruthy();
      expect(screen.getByRole("button", { name: "Start range" })).toBeTruthy();
      expect(screen.getByRole("button", { name: "Create past range" })).toBeTruthy();
    });
  });
});

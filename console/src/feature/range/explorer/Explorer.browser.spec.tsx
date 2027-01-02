// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  label,
  lineplot,
  NotFoundError,
  panel,
  ranger,
  type Synnax,
  view,
} from "@synnaxlabs/client";
import { createTestClient, rejectRequests } from "@synnaxlabs/client/testutil";
import { CSS } from "@synnaxlabs/lyra/css";
import { ClockProvider } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { computed, resolve, treatment } from "@synnaxlabs/lyra/styletest";
import { Telem } from "@synnaxlabs/lyra/telem";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { color, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import {
  type FC,
  type PropsWithChildren,
  type ReactElement,
  useSyncExternalStore,
} from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import { userEvent } from "vitest/browser";

import { Range } from "@/feature/range";
import { createTestLabel } from "@/platform/label/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { createPlannedTestRange, createTestRange } from "@/platform/range/testutil";
import {
  createTabWrapper,
  createTestView,
  expectNarrowToolbar,
  openFilterProperty,
  openSortMenu,
} from "@/platform/view/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  awaitTextEditing,
  awaitTextEditingElement,
  centerOf,
  commitTextEdit,
  createTestClientWithGrants,
  createTestStore,
  getBySelector,
  getCaret,
  guideLineOf,
  guideLinesShown,
  isPlutoDisabled,
  openContextMenu,
  openSubmenu,
  pickOption,
  renderLazy,
  resolveFocusedTab,
  selectRange,
  type TestStore,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

const { Content: Explorer } = Range.Explorer.TAB;

interface RenderOptions {
  /** The Core a copied link names. */
  core?: Session.Core.Core;
  /** The saved view the tab shows. The tab shows all ranges when absent. */
  shown?: view.View;
  /** The width of the pane that holds the explorer, as CSS. */
  width?: string;
  /** The clock the explorer reads. Defaults to the real clock. */
  clock?: LaggingClock;
}

/** A clock that runs behind the real time until the spec makes it catch up. */
interface LaggingClock {
  Provider: FC<PropsWithChildren>;
  catchUp: () => Promise<void>;
}

/**
 * Creates a clock that runs behind the real time by lag. A spec moves its ranges across
 * a stage with catchUp, so no range of the spec starts or ends while the spec runs.
 */
const createLaggingClock = (lag: TimeSpan): LaggingClock => {
  let behind = lag;
  const listeners = new Set<() => void>();
  const subscribe = (listener: () => void): (() => void) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  };
  const getBehind = (): TimeSpan => behind;
  const Provider = ({ children }: PropsWithChildren): ReactElement => {
    const current = useSyncExternalStore(subscribe, getBehind);
    const clock = (): TimeStamp => TimeStamp.now().sub(current);
    return <ClockProvider value={clock}>{children}</ClockProvider>;
  };
  const catchUp = async (): Promise<void> =>
    await act(async () => {
      behind = TimeSpan.ZERO;
      listeners.forEach((listener) => listener());
    });
  return { Provider, catchUp };
};

/** Renders the explorer in a tab. */
const renderExplorer = async (
  as: Synnax = client,
  { core, shown, width, clock }: RenderOptions = {},
): Promise<TestStore> => {
  const { wrapper, store } = await createTabWrapper({
    client,
    as,
    tab:
      shown == null
        ? { variant: "view", type: Range.Explorer.TAB_TYPE }
        : { variant: "resource", resource: view.resourceID(shown.key) },
    store:
      core == null
        ? undefined
        : await createTestStore({ preloadedState: createCoreState([core], core.key) }),
  });
  await renderLazy(
    <>
      <div
        style={{
          display: "flex",
          flexDirection: "column",
          flex: 1,
          minHeight: 0,
          width,
        }}
      >
        {clock == null ? (
          <Explorer />
        ) : (
          <clock.Provider>
            <Explorer />
          </clock.Provider>
        )}
      </div>
      <Modals.Stack />
    </>,
    { wrapper },
  );
  await screen.findByText("All ranges");
  return store;
};

const createRange = async (
  name: string,
  extra: Partial<ranger.New> = {},
): Promise<ranger.Range> => await createTestRange(client, { name, ...extra });

/** Creates a label, one range with it, and one without it, each named after token. */
const createLabeled = async (
  token: string,
): Promise<{
  label: label.Label;
  labeled: ranger.Range;
  other: ranger.Range;
}> => {
  const label = await createTestLabel(client, {
    name: uniqueName("label"),
    color: { type: "fixed", value: "#000000" },
  });
  const labeled = await createRange(`${token} labeled`, { labels: [label.key] });
  const other = await createRange(`${token} other`);
  return { label, labeled, other };
};

/** @returns the time as the date time editor reads it, such as 2026-08-23 14:05. */
const localMinute = (time: TimeStamp): string => {
  const d = time.date();
  const pad = (n: number): string => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(
    d.getHours(),
  )}:${pad(d.getMinutes())}`;
};

const search = async (term: string): Promise<void> => {
  const input =
    await screen.findByPlaceholderText<HTMLInputElement>("Search ranges...");
  fireEvent.change(input, { target: { value: term } });
};

/** @returns the list item of the named range. */
const itemOf = (name: string): HTMLElement => screen.getByRole("listitem", { name });

/** Waits for the list item of the named range. A search tints its term in names. */
const findItem = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("listitem", { name });

/**
 * Waits for the list item of the named range once the search for term lands. The item
 * mounts again when the search lands, which closes a picker or swatch opened before.
 */
const findSearchedItem = async (name: string, term: string): Promise<HTMLElement> =>
  await waitFor(() => {
    const item = itemOf(name);
    within(item).getByText(term, { selector: "mark" });
    return item;
  });

/** @returns the keys of the tabs that the selected panel shows. */
const focusedTabs = (store: TestStore): string[] => {
  const state = store.getState();
  const panelKey = Session.Panel.selectSelected(state);
  return panelKey == null ? [] : Session.Panel.selectSelectedTabs(state, panelKey);
};

const checkboxOf = (name: string): HTMLInputElement =>
  within(itemOf(name)).getByRole<HTMLInputElement>("checkbox", { name: "Select" });

/**
 * Searches for the range, then opens the context menu on it once the search lands, so
 * the item does not mount again and end a rename that the menu started.
 */
const openMenuOf = async (rng: ranger.Range): Promise<void> => {
  await search(rng.name);
  await findSearchedItem(rng.name, rng.name);
  await openContextMenu(() => itemOf(rng.name));
};

const menuItem = async (name: string): Promise<HTMLElement> =>
  await screen.findByRole("menuitem", { name });

describe("range/explorer/Explorer", () => {
  describe("filter", () => {
    it("should keep the ranges with a picked label and restore the rest when its chip goes", async () => {
      const token = uniqueToken();
      const { label, labeled, other } = await createLabeled(token);
      await renderExplorer();
      // Other specs make ranges that sort above these, so a search shows them alone.
      await search(token);
      await findItem(other.name);
      await openFilterProperty("Labels");
      await pickOption(label.name, "Search labels...");
      await waitFor(() => {
        expect(screen.queryByRole("listitem", { name: other.name })).toBeNull();
        expect(itemOf(labeled.name)).toBeTruthy();
      });
      fireEvent.click(screen.getByRole("button", { name: "Remove Labels filter" }));
      await findItem(other.name);
    });

    it("should keep the ranges in a picked stage and name the stage in its chip", async () => {
      const token = uniqueToken();
      const running = await createRange(`${token} running`, {
        timeRange: new TimeRange(TimeStamp.now(), TimeStamp.MAX),
      });
      const end = TimeStamp.now().sub(TimeSpan.days(1));
      const done = await createRange(`${token} done`, {
        timeRange: new TimeRange(end.sub(TimeSpan.hours(1)), end),
      });
      await renderExplorer();
      await search(token);
      await findItem(done.name);
      const stage = await openFilterProperty("Stage");
      fireEvent.click(within(stage).getByRole("option", { name: /In progress$/ }));
      await waitFor(() => {
        expect(screen.queryByRole("listitem", { name: done.name })).toBeNull();
        expect(itemOf(running.name)).toBeTruthy();
      });
      expect(screen.getByRole("button", { name: /In progress$/ })).toBeTruthy();
      expect(screen.getByRole("button", { name: "Remove Stage filter" })).toBeTruthy();
    });

    /** Filters the ranges named with token to In progress, and waits for the answer. */
    const filterInProgress = async (token: string): Promise<void> => {
      const start = TimeStamp.now().sub(TimeSpan.minutes(2));
      const done = await createRange(`${token} done`, {
        timeRange: new TimeRange(start, start.add(TimeSpan.MINUTE)),
      });
      await search(token);
      await findItem(done.name);
      const stage = await openFilterProperty("Stage");
      fireEvent.click(within(stage).getByRole("option", { name: /In progress$/ }));
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: done.name })).toBeNull(),
      );
    };

    it("should list a range created after its stage filter is set", async () => {
      const token = uniqueToken();
      await renderExplorer();
      await filterInProgress(token);
      const created = await createRange(`${token} created`, {
        timeRange: new TimeRange(TimeStamp.now(), TimeStamp.MAX),
      });
      await findItem(created.name);
    });

    // The explorer's clock lags the ranges below, which cross the stage only when it
    // catches up.
    const LAG = TimeSpan.minutes(90);

    it("should list a planned range once it starts", async () => {
      const token = uniqueToken();
      const clock = createLaggingClock(LAG);
      await renderExplorer(client, { clock });
      await filterInProgress(token);
      const start = TimeStamp.now().sub(TimeSpan.HOUR);
      const planned = await createRange(`${token} planned`, {
        timeRange: new TimeRange(start, TimeStamp.MAX),
      });
      // The list holds the planned range once this later one shows.
      const running = await createRange(`${token} running`, {
        timeRange: new TimeRange(start.sub(TimeSpan.HOUR), TimeStamp.MAX),
      });
      await findItem(running.name);
      expect(screen.queryByRole("listitem", { name: planned.name })).toBeNull();
      await clock.catchUp();
      await findItem(planned.name);
    });

    it("should drop a running range once an end set later passes", async () => {
      const token = uniqueToken();
      const running = await createRange(`${token} running`, {
        timeRange: new TimeRange(TimeStamp.now().sub(TimeSpan.hours(2)), TimeStamp.MAX),
      });
      const clock = createLaggingClock(LAG);
      await renderExplorer(client, { clock });
      await filterInProgress(token);
      await findItem(running.name);
      const end = TimeStamp.now().sub(TimeSpan.HOUR);
      expect(
        await client.ranges.dispatch(
          running.key,
          ranger.set({ path: ["time_range", "end"], value: end.valueOf().toString() }),
        ),
      ).toBe(true);
      await clock.catchUp();
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: running.name })).toBeNull(),
      );
    });

    it("should drop a range from its stage filter once the range ends", async () => {
      const token = uniqueToken();
      const start = TimeStamp.now().sub(TimeSpan.hours(2));
      const ending = await createRange(`${token} ending`, {
        timeRange: new TimeRange(start, start.add(TimeSpan.HOUR)),
      });
      const running = await createRange(`${token} running`, {
        timeRange: new TimeRange(start, TimeStamp.MAX),
      });
      const clock = createLaggingClock(LAG);
      await renderExplorer(client, { clock });
      await filterInProgress(token);
      expect(itemOf(ending.name)).toBeTruthy();
      await clock.catchUp();
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: ending.name })).toBeNull(),
      );
      expect(itemOf(running.name)).toBeTruthy();
    });

    it("should keep the ranges in a time preset and name the preset in its chip", async () => {
      const token = uniqueToken();
      const recent = await createRange(`${token} recent`);
      const start = TimeStamp.now().sub(TimeSpan.days(30));
      const old = await createRange(`${token} old`, {
        timeRange: new TimeRange(start, start.add(TimeSpan.seconds(10))),
      });
      await renderExplorer();
      await search(token);
      await findItem(old.name);
      const time = await openFilterProperty("Time");
      fireEvent.click(within(time).getByRole("option", { name: "Last 7 days" }));
      await waitFor(() => {
        expect(screen.queryByRole("listitem", { name: old.name })).toBeNull();
        expect(itemOf(recent.name)).toBeTruthy();
      });
      expect(screen.getByRole("button", { name: "last 7 days" })).toBeTruthy();
    });

    /** Types a time into the From or To field of the time filter. */
    const setBound = async (
      time: HTMLElement,
      name: string,
      value: TimeStamp,
    ): Promise<void> => {
      fireEvent.click(within(time).getByRole("button", { name }));
      const field = await waitFor(() => {
        const el = document.activeElement;
        if (!(el instanceof HTMLInputElement)) throw new Error("no open editor");
        return el;
      });
      fireEvent.change(field, { target: { value: localMinute(value) } });
      fireEvent.keyDown(field, { key: "Enter" });
    };

    it.each([
      { name: "From", offset: TimeSpan.days(2), start: TimeSpan.ZERO },
      { name: "To", offset: TimeSpan.days(-60), start: TimeSpan.days(-7) },
    ])(
      "should keep a $name outside the last week as the first edit of the filter",
      async ({ name, offset, start }) => {
        const date = new Date(TimeStamp.now().add(offset).date());
        date.setSeconds(0, 0);
        const typed = new TimeStamp(date);
        await renderExplorer();
        const time = await openFilterProperty("Time");
        await setBound(time, name, typed);
        const from = typed.add(start);
        const shown = new TimeRange(from, from.add(TimeSpan.days(7))).toPrettyString();
        expect(await screen.findByRole("button", { name: shown })).toBeTruthy();
      },
    );

    it("should keep the ranges in a custom time range and show it in its chip", async () => {
      const token = uniqueToken();
      // The editor reads minutes, so the bounds fall on whole minutes.
      const date = new Date(TimeStamp.now().sub(TimeSpan.days(60)).date());
      date.setSeconds(0, 0);
      const from = new TimeStamp(date);
      const to = from.add(TimeSpan.hours(1));
      const inside = await createRange(`${token} inside`, {
        timeRange: new TimeRange(from.add(TimeSpan.minutes(10)), to),
      });
      const outside = await createRange(`${token} outside`);
      await renderExplorer();
      await search(token);
      await findItem(outside.name);
      const time = await openFilterProperty("Time");
      await setBound(time, "From", from);
      await setBound(time, "To", to);
      await setBound(time, "To", from.sub(TimeSpan.hours(1)));
      expect(await screen.findByText("End must not be before the start")).toBeTruthy();
      fireEvent.keyDown(document.activeElement as HTMLElement, { key: "Escape" });
      await waitFor(() => {
        expect(screen.queryByRole("listitem", { name: outside.name })).toBeNull();
        expect(itemOf(inside.name)).toBeTruthy();
      });
      const shown = new TimeRange(from, to).toPrettyString();
      expect(screen.getByRole("button", { name: shown })).toBeTruthy();
    });

    it("should keep the children of a picked parent", async () => {
      const token = uniqueToken();
      const parent = await createRange(`${token} parent`);
      const child = await createRange(`${token} child`, { parent: parent.key });
      const other = await createRange(`${token} other`);
      await renderExplorer();
      await search(token);
      await findItem(other.name);
      const picker = await openFilterProperty("Parent");
      await pickOption(parent.name, "Search ranges...", picker);
      await waitFor(() => {
        expect(screen.queryByRole("listitem", { name: other.name })).toBeNull();
        expect(itemOf(child.name)).toBeTruthy();
      });
    });

    it("should show the chip of a stored view that filters by one label", async () => {
      const { label, labeled, other } = await createLabeled(uniqueToken());
      // A 0.61 view stores a sole labels filter outside an and.
      const stored = await createTestView(client, {
        name: uniqueName("view"),
        type: "range",
        where: { labels: [label.key] },
      });
      await renderExplorer(client, { shown: stored });
      await screen.findByText(labeled.name);
      expect(screen.getByRole("button", { name: "Remove Labels filter" })).toBeTruthy();
      expect(screen.queryByText(other.name)).toBeNull();
    });
  });

  describe("search", () => {
    it("should show a match under its parent and leave out the other children", async () => {
      const token = uniqueToken();
      const parent = await createRange(uniqueName("parent"));
      const match = await createRange(`${token} match`, { parent: parent.key });
      const sibling = await createRange(uniqueName("sibling"), {
        parent: parent.key,
      });
      await renderExplorer();
      await search(token);
      await findItem(match.name);
      // The list reads no page for the tree until it reads the term.
      within(itemOf(parent.name)).getByRole("button", { name: "Collapse" });
      expect(screen.queryByText(sibling.name)).toBeNull();
    });

    it("should hide the matches of a range that collapses and show them on expand", async () => {
      const token = uniqueToken();
      const parent = await createRange(uniqueName("parent"));
      const match = await createRange(`${token} match`, { parent: parent.key });
      await renderExplorer();
      await search(token);
      await findItem(match.name);
      fireEvent.click(
        within(itemOf(parent.name)).getByRole("button", { name: "Collapse" }),
      );
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: match.name })).toBeNull(),
      );
      fireEvent.click(
        within(itemOf(parent.name)).getByRole("button", { name: "Expand" }),
      );
      await findItem(match.name);
    });

    it("should show the error of a search whose ranges above fail to read, not the last matches", async () => {
      const [first, second] = [uniqueToken(), uniqueToken()];
      const holder = await createRange(uniqueName("holder"));
      const shown = await createRange(`${first} shown`, { parent: holder.key });
      const top = await createRange(uniqueName("top"));
      const parent = await createRange(uniqueName("parent"), { parent: top.key });
      await createRange(`${second} match`, { parent: parent.key });
      const as = createTestClient();
      // Only the read of the range above the second match fails. The tree lists the top
      // range, so the range under it is not cached.
      const spy = rejectRequests(
        as,
        (target, req) =>
          target === "/range/retrieve" && JSON.stringify(req).includes(parent.key),
        new Error("parent read failed"),
      );
      onTestFinished(() => spy.mockRestore());
      await renderExplorer(as);
      await search(first);
      await findItem(shown.name);
      await search(second);
      await screen.findByText("Failed to search ranges");
      expect(screen.queryByRole("listitem", { name: shown.name })).toBeNull();
    });

    it("should drop a deleted range that holds matches", async () => {
      const token = uniqueToken();
      const holder = await createRange(uniqueName("holder"));
      const other = await createRange(uniqueName("other"));
      const gone = await createRange(`${token} gone`, { parent: holder.key });
      const kept = await createRange(`${token} kept`, { parent: other.key });
      await renderExplorer();
      await search(token);
      await findItem(gone.name);
      within(itemOf(holder.name)).getByRole("button", { name: "Collapse" });
      await findItem(kept.name);
      await client.ranges.delete([gone.key, holder.key]);
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: holder.name })).toBeNull(),
      );
      expect(itemOf(kept.name)).toBeTruthy();
    });

    it("should regroup a match when another client moves the range above it", async () => {
      const token = uniqueToken();
      const first = await createRange(uniqueName("first"));
      const second = await createRange(uniqueName("second"));
      const holder = await createRange(uniqueName("holder"), {
        parent: first.key,
      });
      const match = await createRange(`${token} match`, { parent: holder.key });
      await renderExplorer();
      await search(token);
      await findItem(match.name);
      await findItem(first.name);
      expect(screen.queryByRole("listitem", { name: second.name })).toBeNull();
      const remote = createTestClient();
      // A dispatch applies only to a range that the client holds.
      await remote.ranges.retrieve(holder.key);
      await remote.ranges.dispatch(
        holder.key,
        ranger.set({ path: ["parent"], value: second.key }),
      );
      await findItem(second.name);
      expect(screen.queryByRole("listitem", { name: first.name })).toBeNull();
    });

    it("should reorder the ranges above the matches when another client retimes one", async () => {
      const token = uniqueToken();
      const now = TimeStamp.now();
      const older = await createRange(uniqueName("older"), {
        timeRange: new TimeRange(now.sub(TimeSpan.hours(1)), now),
      });
      const newer = await createRange(uniqueName("newer"));
      await createRange(`${token} a`, { parent: older.key });
      await createRange(`${token} b`, { parent: newer.key });
      await renderExplorer();
      await search(token);
      await findItem(`${token} b`);
      await findItem(`${token} a`);
      const holders = () =>
        screen
          .getAllByRole("listitem")
          .map((el) => el.getAttribute("aria-label"))
          .filter((name) => name === older.name || name === newer.name);
      expect(holders()).toEqual([newer.name, older.name]);
      const remote = createTestClient();
      // A dispatch applies only to a range that the client holds.
      await remote.ranges.retrieve(newer.key);
      await remote.ranges.dispatch(
        newer.key,
        ranger.set({
          path: ["timeRange"],
          value: new TimeRange(now.sub(TimeSpan.hours(2)), now.sub(TimeSpan.hours(1)))
            .numeric,
        }),
      );
      await waitFor(() => expect(holders()).toEqual([older.name, newer.name]));
    });

    it("should show the first 100 matches and say so", async () => {
      const token = uniqueToken();
      // Ended long ago, so the ranges never crowd the running or recent ranges that
      // specs in parallel read from the shared Core.
      const start = TimeStamp.now().sub(TimeSpan.days(365));
      const matches = await client.ranges.create(
        Array.from({ length: 101 }, (_, i) => ({
          name: `${token} ${i}`,
          timeRange: new TimeRange(start, start.add(TimeSpan.seconds(10))),
        })),
      );
      onTestFinished(async () => await client.ranges.delete(matches.map((r) => r.key)));
      await renderExplorer();
      await search(token);
      await screen.findByText(/Showing the first 100 matches\./);
    });
  });

  describe("context menu", () => {
    it("should open the overview of the range", async () => {
      const rng = await createRange(uniqueName("open"));
      const store = await renderExplorer();
      await openMenuOf(rng);
      fireEvent.click(await menuItem("Open"));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
      expect(tab.resource).toEqual(ranger.resourceID(rng.key));
    });

    it("should rename the range in place", async () => {
      const rng = await createRange(uniqueName("rename"));
      await renderExplorer();
      await openMenuOf(rng);
      fireEvent.click(await menuItem("Rename"));
      const renamed = uniqueName("renamed");
      commitTextEdit(await awaitTextEditing(List.itemNameID(rng.key)), renamed);
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).name).toBe(renamed),
      );
    });

    it("should rename the copy that was right-clicked when two lists show the range", async () => {
      const rng = await createRange(uniqueName("rename"));
      const { wrapper } = await createTabWrapper({
        client,
        tab: { variant: "view", type: Range.Explorer.TAB_TYPE },
      });
      await renderLazy(
        <>
          <Explorer />
          <Explorer />
        </>,
        { wrapper },
      );
      for (const input of await screen.findAllByPlaceholderText("Search ranges..."))
        fireEvent.change(input, { target: { value: rng.name } });
      // A list can replace the node of a line as its reads land, so each step finds the
      // second copy again.
      const second = (): HTMLElement => {
        const copies = screen.getAllByRole("listitem", { name: rng.name });
        expect(copies).toHaveLength(2);
        return copies[1];
      };
      await waitFor(() => {
        const copies = screen.getAllByRole("listitem", { name: rng.name });
        expect(copies).toHaveLength(2);
        copies.forEach((copy) =>
          within(copy).getByText(rng.name, { selector: "mark" }),
        );
      });
      await openContextMenu(second);
      fireEvent.click(await menuItem("Rename"));
      const editing = await awaitTextEditingElement();
      expect(second().contains(editing)).toBe(true);
    });

    it("should start a planned range now with no end", async () => {
      const planned = await createPlannedTestRange(client, uniqueName("planned"));
      await renderExplorer();
      await openMenuOf(planned);
      fireEvent.click(await menuItem("Start"));
      await waitFor(async () => {
        const { timeRange } = await client.ranges.retrieve(planned.key);
        expect(timeRange.start.before(TimeStamp.now())).toBe(true);
        expect(timeRange.end.equals(TimeStamp.MAX)).toBe(true);
      });
    });

    it("should start a planned range now and keep its end", async () => {
      // A whole second reads the same as a float, as the stage moves read time.
      const end = TimeStamp.seconds(Math.floor(TimeStamp.now().seconds) + 7200);
      const planned = await createRange(uniqueName("planned"), {
        timeRange: new TimeRange(end.sub(TimeSpan.HOUR), end),
      });
      await renderExplorer();
      await openMenuOf(planned);
      fireEvent.click(await menuItem("Start"));
      await waitFor(async () => {
        const { timeRange } = await client.ranges.retrieve(planned.key);
        expect(timeRange.start.before(TimeStamp.now())).toBe(true);
        expect(timeRange.end).toEqual(end);
      });
    });

    it("should stop a running range", async () => {
      const running = await createRange(uniqueName("running"), {
        timeRange: new TimeRange(TimeStamp.now(), TimeStamp.MAX),
      });
      await renderExplorer();
      await openMenuOf(running);
      fireEvent.click(await menuItem("Stop"));
      await waitFor(async () => {
        const { timeRange } = await client.ranges.retrieve(running.key);
        expect(timeRange.end.equals(TimeStamp.MAX)).toBe(false);
      });
    });

    it("should copy a link to the range on Copy > Link", async () => {
      const writeText = stubClipboardWriteText();
      const rng = await createRange(uniqueName("linked"));
      await renderExplorer(client, { core: createCore("test") });
      await openMenuOf(rng);
      const copy = await openSubmenu("Copy");
      fireEvent.click(within(copy).getByRole("menuitem", { name: "Link" }));
      await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
      expect(writeText.mock.calls[0][0]).toEqual(
        expect.stringContaining(`?type=range&key=${rng.key}`),
      );
    });

    it("should take a deleted range out of the selection", async () => {
      const token = uniqueToken();
      const kept = await createRange(`${token} kept`);
      const gone = await createRange(`${token} gone`);
      await renderExplorer();
      await search(token);
      await findSearchedItem(kept.name, token);
      await findSearchedItem(gone.name, token);
      fireEvent.click(checkboxOf(kept.name));
      fireEvent.click(checkboxOf(gone.name));
      await screen.findByText("2 selected");
      await client.ranges.delete(gone.key);
      await screen.findByText("1 selected");
      expect(checkboxOf(kept.name).checked).toBe(true);
    });

    it("should act on a selected range that is scrolled out of the list", async () => {
      const writeText = stubClipboardWriteText();
      const token = uniqueToken();
      // Ended long ago, so the ranges never crowd those that specs in parallel read.
      const start = TimeStamp.now().sub(TimeSpan.days(365));
      const ranges = await client.ranges.create(
        Array.from({ length: 60 }, (_, i) => ({
          name: `${token} ${i}`,
          timeRange: new TimeRange(
            start.add(TimeSpan.seconds(i)),
            start.add(TimeSpan.hours(1)),
          ),
        })),
      );
      onTestFinished(async () => await client.ranges.delete(ranges.map((r) => r.key)));
      const [newest, oldest] = [ranges[59].name, ranges[0].name];
      await renderExplorer();
      await search(token);
      await findSearchedItem(newest, token);
      fireEvent.click(checkboxOf(newest));
      const list = screen.getByRole("list", { name: "Ranges" });
      await waitFor(() => {
        list.scrollTop = list.scrollHeight;
        itemOf(oldest);
      });
      expect(screen.queryByRole("listitem", { name: newest })).toBeNull();
      fireEvent.click(checkboxOf(oldest));
      await screen.findByText("2 selected");
      await openContextMenu(() => itemOf(oldest));
      const copy = await openSubmenu("Copy");
      fireEvent.click(within(copy).getByRole("menuitem", { name: "Names" }));
      await waitFor(() =>
        expect(writeText).toHaveBeenCalledWith(`${newest}\n${oldest}`),
      );
    });

    it("should open a new line plot of the range on Plot", async () => {
      const rng = await createRange(uniqueName("plotted"));
      const store = await renderExplorer();
      await openMenuOf(rng);
      fireEvent.click(await menuItem("Plot"));
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) =>
          t.variant === "resource" &&
          t.resource.type === lineplot.TYPE_RESOURCE_ID.type,
      );
      if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
      const plot = await client.linePlots.retrieve({ key: tab.resource.key });
      expect(plot.name).toBe(`Plot for ${rng.name}`);
      expect(plot.ranges).toEqual([
        expect.objectContaining({ variant: "key", key: rng.key }),
      ]);
    });

    it("should add the range to a plot in the panel, and check a plot that shows it", async () => {
      const shown = await createRange(uniqueName("shown"));
      const added = await createRange(uniqueName("added"));
      const store = await renderExplorer();
      await openMenuOf(shown);
      fireEvent.click(await menuItem("Plot"));
      const tab = await resolveFocusedTab(
        store,
        client,
        (t) =>
          t.variant === "resource" &&
          t.resource.type === lineplot.TYPE_RESOURCE_ID.type,
      );
      if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
      const plotName = `Plot for ${shown.name}`;
      await openMenuOf(shown);
      const shownPlots = await openSubmenu("Add to plot");
      await waitFor(() =>
        expect(
          isPlutoDisabled(within(shownPlots).getByRole("menuitem", { name: plotName })),
        ).toBe(true),
      );
      await openMenuOf(added);
      const addedPlots = await openSubmenu("Add to plot");
      fireEvent.click(
        await within(addedPlots).findByRole("menuitem", { name: plotName }),
      );
      await waitFor(async () => {
        const plot = await client.linePlots.retrieve({ key: tab.resource.key });
        expect(plot.ranges).toEqual([
          expect.objectContaining({ variant: "key", key: shown.key }),
          expect.objectContaining({ variant: "key", key: added.key }),
        ]);
      });
    });

    it("should add a label that the menu search finds", async () => {
      const lbl = await createTestLabel(client, {
        name: uniqueName("found"),
        color: { type: "fixed", value: "#000000" },
      });
      const rng = await createRange(uniqueName("found"));
      await renderExplorer();
      await openMenuOf(rng);
      fireEvent.keyDown(screen.getByRole("menu"), { key: lbl.name[0] });
      fireEvent.change(await screen.findByPlaceholderText("Search..."), {
        target: { value: lbl.name },
      });
      fireEvent.click(
        await screen.findByRole("menuitem", { name: new RegExp(lbl.name) }),
      );
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).labels).toEqual([lbl.key]),
      );
    });

    it("should favorite the range, then offer Unfavorite", async () => {
      const rng = await createRange(uniqueName("favorite"));
      const store = await renderExplorer();
      await openMenuOf(rng);
      expect(screen.queryByRole("menuitem", { name: "Unfavorite" })).toBeNull();
      fireEvent.click(await menuItem("Favorite"));
      await waitFor(() =>
        expect(selectRange(store.getState(), rng.key)?.variant).toBe("persisted"),
      );
      await openContextMenu(() => itemOf(rng.name));
      fireEvent.click(await menuItem("Unfavorite"));
      await waitFor(() =>
        expect(selectRange(store.getState(), rng.key)).toBeUndefined(),
      );
    });

    it("should open the create modal under the range on Start child range", async () => {
      const parent = await createRange(uniqueName("parent"));
      await renderExplorer();
      await openMenuOf(parent);
      fireEvent.click(await menuItem("Start child range"));
      const name = await screen.findByLabelText("Range name");
      const modal = name.closest<HTMLElement>(".console-range-create-layout");
      if (modal == null) throw new Error("create modal not found");
      // The parent select of the modal names the range.
      await within(modal).findByText(parent.name);
    });

    it("should delete the range after the confirm", async () => {
      const rng = await createRange(uniqueName("delete"));
      const store = await renderExplorer();
      store.dispatch(Session.Range.add({ variant: "persisted", key: rng.key }));
      await openMenuOf(rng);
      fireEvent.click(await menuItem("Delete"));
      await screen.findByText(`Are you sure you want to delete ${rng.name}?`);
      fireEvent.click(findButton("Delete"));
      await waitFor(() =>
        expect(screen.queryByRole("listitem", { name: rng.name })).toBeNull(),
      );
      expect(selectRange(store.getState(), rng.key)).toBeUndefined();
      await waitFor(
        async () =>
          await expect(client.ranges.retrieve(rng.key)).rejects.toThrow(NotFoundError),
      );
    });
  });

  describe("item", () => {
    it("should draw the start and the span with tabular digits", async () => {
      const rng = await createRange(uniqueName("digits"));
      await renderExplorer();
      await search(rng.name);
      const item = await findItem(rng.name);
      const { start, span } = rng.timeRange;
      const day = Telem.Text.describeDay(start, TimeStamp.now());
      const full = `${day} ${Telem.Text.formatTime(start, TimeSpan.MINUTE)}`;
      expect(treatment(within(item).getByText(full))).toBe("numeric");
      expect(treatment(within(item).getByText(span.toString("semantic")))).toBe(
        "numeric",
      );
    });

    it("should open the overview of the range on a plain click", async () => {
      const rng = await createRange(uniqueName("click"));
      const store = await renderExplorer();
      await search(rng.name);
      fireEvent.click(await findItem(rng.name));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("focused tab is not a resource");
      expect(tab.resource).toEqual(ranger.resourceID(rng.key));
      expect(checkboxOf(rng.name).checked).toBe(false);
    });

    it.each([
      ["Shift", { shiftKey: true }],
      ["Ctrl", { ctrlKey: true }],
      ["Cmd", { metaKey: true }],
    ])("should select the range without opening it on a %s click", async (_, key) => {
      const rng = await createRange(uniqueName("modifier"));
      const store = await renderExplorer();
      await search(rng.name);
      const before = focusedTabs(store);
      fireEvent.click(await findItem(rng.name), key);
      await waitFor(() => expect(checkboxOf(rng.name).checked).toBe(true));
      expect(focusedTabs(store)).toEqual(before);
    });

    it("should select the range without opening it on a click of its checkbox", async () => {
      const rng = await createRange(uniqueName("checkbox"));
      const store = await renderExplorer();
      await search(rng.name);
      await findItem(rng.name);
      const before = focusedTabs(store);
      fireEvent.click(checkboxOf(rng.name));
      await waitFor(() => expect(checkboxOf(rng.name).checked).toBe(true));
      expect(focusedTabs(store)).toEqual(before);
    });

    it("should show no start for a range with no start", async () => {
      const planned = await createPlannedTestRange(client, uniqueName("planned"));
      await renderExplorer();
      const item = await findItem(planned.name);
      const when = within(item).getByRole("group", { name: "Time range" });
      expect(when.textContent).toBe("Planned");
    });
  });

  describe("labels", () => {
    it("should add and remove a label from the picker of an item", async () => {
      const token = uniqueToken();
      const label = await createTestLabel(client, {
        name: uniqueName("label"),
        color: { type: "fixed", value: "#000000" },
      });
      const rng = await createRange(`${token} labeled`);
      // A list narrower than 80rem hides the labels.
      await renderExplorer(client, { width: "100rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      fireEvent.click(within(item).getByRole("button", { name: "Labels" }));
      await pickOption(label.name, "Search labels...");
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).labels).toEqual([label.key]),
      );
      fireEvent.click(await within(item).findByLabelText(`Remove ${label.name}`));
      await waitFor(async () =>
        expect((await client.ranges.retrieve(rng.key)).labels).toEqual([]),
      );
    });
  });

  describe("name", () => {
    // Longer than the room that labels can take from a name.
    const longName = (token: string): string =>
      `${token} propellant loading and ignition sequence with a long name`;

    const nameOf = (item: HTMLElement): HTMLElement =>
      getBySelector(item, ".console-range-item__name > .lyra-text");

    const isCut = (item: HTMLElement): boolean => {
      const name = nameOf(item);
      return name.scrollWidth > name.clientWidth;
    };

    const createLabels = async (count: number): Promise<label.Key[]> => {
      const labels = await client.labels.create(
        Array.from({ length: count }, (_, i) => ({
          name: uniqueName(`label ${i}`),
          color: { type: "fixed" as const, value: "#000000" },
        })),
      );
      return labels.map(({ key }) => key);
    };

    it("should show a long name in full when no range has labels", async () => {
      const token = uniqueToken();
      const rng = await createRange(longName(token));
      await renderExplorer(client, { width: "200rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      await waitFor(() => expect(isCut(item)).toBe(false));
    });

    it("should show a long name in full beside labels that fit", async () => {
      const token = uniqueToken();
      const rng = await createRange(longName(token), { labels: await createLabels(1) });
      await renderExplorer(client, { width: "200rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      await within(item).findByText(/^label 0/);
      await waitFor(() => expect(isCut(item)).toBe(false));
    });

    it("should cut a long name for the labels of its own range only", async () => {
      const token = uniqueToken();
      const plain = await createRange(`${longName(token)} plain`);
      const labeled = await createRange(longName(token), {
        labels: await createLabels(6),
      });
      await renderExplorer(client, { width: "170rem" });
      await search(token);
      const item = await findSearchedItem(labeled.name, token);
      await within(item).findByText(/^label 0/);
      await waitFor(() => {
        expect(isCut(item)).toBe(true);
        expect(isCut(itemOf(plain.name))).toBe(false);
      });
    });

    const getList = (): HTMLElement =>
      getBySelector(document.body, '[style*="200rem"]');

    /** Narrows the list in small steps until it cuts the name of item. */
    const narrowUntilCut = async (item: HTMLElement): Promise<HTMLElement> => {
      const list = getList();
      for (let width = list.clientWidth; !isCut(item); width -= 10) {
        list.style.width = `${width}px`;
        // The labels column settles one frame after the resize.
        for (let i = 0; i < 2; i++)
          await new Promise((resolve) => requestAnimationFrame(resolve));
      }
      return list;
    };

    const expectTagsFit = (item: HTMLElement): void =>
      expect(item.querySelector("[data-stacked], [data-hidden]")).toBeNull();

    it("should give room to the first label and take it back from the last", async () => {
      const token = uniqueToken();
      const label = await createTestLabel(client, {
        name: uniqueName("a label with a long name"),
      });
      const rng = await createRange(longName(token));
      await renderExplorer(client, { width: "200rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      await waitFor(() => expect(isCut(item)).toBe(false));
      const list = await narrowUntilCut(item);
      list.style.width = `${list.clientWidth + 10}px`;
      await waitFor(() => expect(isCut(item)).toBe(false));

      fireEvent.click(within(item).getByRole("button", { name: "Labels" }));
      await pickOption(label.name, "Search labels...");
      await within(item).findByText(label.name);
      await waitFor(() => {
        expect(isCut(item)).toBe(true);
        expectTagsFit(item);
      });

      fireEvent.click(await within(item).findByLabelText(`Remove ${label.name}`));
      await waitFor(() => expect(isCut(item)).toBe(false));
    });

    it("should take back the room of one of two labels", async () => {
      const token = uniqueToken();
      const rng = await createRange(longName(token), { labels: await createLabels(2) });
      await renderExplorer(client, { width: "200rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      await within(item).findByText(/^label 1/);
      await waitFor(() => expect(isCut(item)).toBe(false));
      await narrowUntilCut(item);
      expectTagsFit(item);

      fireEvent.click(await within(item).findByLabelText(/^Remove label 1/));
      await waitFor(() => expect(isCut(item)).toBe(false));
    });

    it("should show a long name in full when stacked labels fit again", async () => {
      const token = uniqueToken();
      const rng = await createRange(longName(token), { labels: await createLabels(2) });
      await renderExplorer(client, { width: "200rem" });
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      await within(item).findByText(/^label 1/);
      await waitFor(() => expect(isCut(item)).toBe(false));
      const list = getList();
      list.style.width = "105rem";
      await waitFor(() =>
        expect(item.querySelector("[data-stacked], [data-hidden]")).not.toBeNull(),
      );

      list.style.width = "200rem";
      await waitFor(() => {
        expectTagsFit(item);
        expect(isCut(item)).toBe(false);
      });
    });
  });

  describe("color", () => {
    it("should set the color of a range from the swatch of its item", async () => {
      const token = uniqueToken();
      const rng = await createRange(`${token} colored`);
      await renderExplorer();
      await search(token);
      const item = await findSearchedItem(rng.name, token);
      fireEvent.click(within(item).getByRole("button", { name: "Color" }));
      // A range with no color opens the picker on its palettes.
      fireEvent.click(await screen.findByText("Custom"));
      const hex = await screen.findByLabelText("Hex");
      fireEvent.change(hex, { target: { value: "123456" } });
      // The first Escape leaves the field, and the second closes the picker.
      fireEvent.keyDown(hex, { key: "Escape", code: "Escape" });
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(async () => {
        const { color: stored } = await client.ranges.retrieve(rng.key);
        expect(stored).toEqual({ type: "fixed", value: color.construct("#123456") });
      });
    });
  });

  describe("timeline", () => {
    it("should leave a range with no start out of the default window", async () => {
      const token = uniqueToken();
      const planned = await createPlannedTestRange(client, `${token} planned`);
      const running = await createRange(`${token} running`);
      await renderExplorer();
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      // The search keeps the ranges of other specs off the axis. Only the tinted term
      // proves that it landed, as the unsearched list can also show just these two.
      await search(token);
      await findSearchedItem(planned.name, token);
      await findSearchedItem(running.name, token);
      expect(
        screen
          .getAllByRole("listitem")
          .map((el) => el.getAttribute("aria-label"))
          .toSorted(),
      ).toEqual([planned.name, running.name].toSorted());
      // A window that reached the unset start would mark years on its axis.
      expect(screen.queryAllByText(/^\d{4}$/)).toEqual([]);
    });

    it("should not call a planned range with no end running", async () => {
      const token = uniqueToken();
      const rng = await createTestRange(client, {
        name: `${token} planned`,
        timeRange: new TimeRange(TimeStamp.now().add(TimeSpan.HOUR), TimeStamp.MAX),
      });
      await renderExplorer();
      await search(token);
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      fireEvent.pointerOver(await screen.findByLabelText(`Zoom to ${rng.name}`), {
        pointerType: "mouse",
      });
      const tip = await screen.findByRole("tooltip", undefined, { timeout: 3000 });
      expect(tip.textContent).toContain(rng.name);
      expect(tip.textContent).not.toContain("Running for");
    });

    it.each([
      ["light", theme.SYNNAX_LIGHT],
      ["dark", theme.SYNNAX_DARK],
    ])(
      "should frame the bar of a range with no color as clearly as text in the %s theme",
      async (_, spec) => {
        const token = uniqueToken();
        const rng = await createRange(`${token} plain`);
        await renderExplorer();
        await search(token);
        fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
        // The bar moves from under the pointer if the search lands after the hover.
        await findSearchedItem(rng.name, token);
        const bar = await screen.findByLabelText(`Zoom to ${rng.name}`);
        const parsed = theme.themeZ.parse(spec);
        CSS.applyVars(bar, Theming.toCSSVars(parsed));
        const { gray } = parsed.colors;
        const fill = () => computed(bar, "background-color");
        const tint = (percent: number) =>
          resolve(`color-mix(in srgb, ${color.hex(gray.l9)} ${percent}%, transparent)`);
        expect(
          color.contrast(computed(bar, "border-top-color"), gray.l0),
        ).toBeGreaterThanOrEqual(4.5);
        expect(fill()).toBe(tint(22));
        // The tooltip opens on a timer, which can fire before a slow hover returns.
        await act(async () => await userEvent.hover(bar));
        expect(fill()).toBe(tint(38));
      },
    );

    it("should zoom to a range on a click of its bar", async () => {
      const token = uniqueToken();
      const rng = await createRange(`${token} zoomed`);
      await renderExplorer();
      await search(token);
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      expect(screen.queryByRole("button", { name: "Fit all" })).toBeNull();
      fireEvent.click(await screen.findByLabelText(`Zoom to ${rng.name}`));
      expect(screen.getByRole("button", { name: "Fit all" })).toBeTruthy();
    });

    it("should pan the window on a drag of the axis", async () => {
      // An axis labels no tick in its last 84 px, so a narrow one can label none,
      // depending on the time of day. A wide one always labels a tick.
      await renderExplorer(client, { width: "200rem" });
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      const axis = await screen.findByRole("group", { name: "Time axis" });
      // The axis lays out its ticks once it measures its width, and a re-render
      // replaces them, so each try reads a tick that is in the document.
      await waitFor(() =>
        expect(treatment(within(axis).getAllByText(/\d/)[0])).toBe("numeric"),
      );
      expect(screen.queryByRole("button", { name: "Fit all" })).toBeNull();
      fireEvent.pointerDown(axis, { clientX: 50, pointerId: 1 });
      fireEvent.pointerMove(axis, { clientX: 20, pointerId: 1 });
      fireEvent.pointerUp(axis, { clientX: 20, pointerId: 1 });
      expect(screen.getByRole("button", { name: "Fit all" })).toBeTruthy();
    });

    it("should keep the axis wide when no range matches the search", async () => {
      await renderExplorer(client, { width: "200rem" });
      await search(uniqueToken());
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      await waitFor(() => expect(screen.queryAllByRole("listitem")).toEqual([]));
      const axis = await screen.findByRole("group", { name: "Time axis" });
      expect(axis.getBoundingClientRect().width).toBeGreaterThan(0);
      await waitFor(() =>
        expect(treatment(within(axis).getAllByText(/\d/)[0])).toBe("numeric"),
      );
    });

    it("should pan the window on a sideways wheel", async () => {
      await renderExplorer();
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      const axis = await screen.findByRole("group", { name: "Time axis" });
      // The timeline takes a wheel only over its tracks, which start at the axis.
      const { left, width } = axis.getBoundingClientRect();
      const clientX = left + width / 2;
      fireEvent.wheel(axis, { deltaY: 30, clientX });
      // Wait a frame so that a wrong pan would have rendered Fit all.
      await new Promise((resolve) => requestAnimationFrame(resolve));
      expect(screen.queryByRole("button", { name: "Fit all" })).toBeNull();
      fireEvent.wheel(axis, { deltaX: 30, clientX });
      expect(await screen.findByRole("button", { name: "Fit all" })).toBeTruthy();
    });

    it("should offer Fit all once a zoom or Now moves the window", async () => {
      await renderExplorer();
      fireEvent.click(await screen.findByRole("button", { name: /Timeline/ }));
      const zoomIn = await screen.findByRole("button", { name: "Zoom in" });
      expect(screen.queryByRole("button", { name: "Fit all" })).toBeNull();
      fireEvent.click(zoomIn);
      fireEvent.click(screen.getByRole("button", { name: "Fit all" }));
      expect(screen.queryByRole("button", { name: "Fit all" })).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Now" }));
      expect(screen.getByRole("button", { name: "Fit all" })).toBeTruthy();
    });
  });

  describe("layout", () => {
    it("should keep the children of an expanded range in sort order in a list", async () => {
      const start = TimeStamp.now().add(TimeSpan.days(30));
      const at = (days: number) => ({
        timeRange: new TimeRange(start.sub(TimeSpan.days(days)), start),
      });
      const parent = await createRange(uniqueName("parent"), at(0));
      const other = await createRange(uniqueName("other"), at(1));
      const child = await createRange(uniqueName("child"), {
        ...at(2),
        parent: parent.key,
      });
      const names = [parent.name, other.name, child.name];
      const listed = () =>
        screen
          .getAllByRole("listitem")
          .map((el) => el.getAttribute("aria-label"))
          .filter((name) => name != null && names.includes(name));
      await renderExplorer();
      await findItem(parent.name);
      fireEvent.click(
        within(itemOf(parent.name)).getByRole("button", { name: "Expand" }),
      );
      await findItem(child.name);
      fireEvent.click(screen.getByRole("button", { name: /List/ }));
      await waitFor(() => expect(listed()).toEqual(names));
    });

    it.each(["Tree", "Timeline"])(
      "should draw a guide line under the caret of an open range on hover in a %s",
      async (layout) => {
        const token = uniqueToken();
        const parent = await createRange(`${token} parent`);
        const child = await createRange(`${token} child`, { parent: parent.key });
        await renderExplorer();
        fireEvent.click(await screen.findByRole("button", { name: layout }));
        // A search opens the ranges above its matches.
        await search(token);
        const childItem = await findSearchedItem(child.name, token);
        const caret = centerOf(getCaret(itemOf(parent.name)));
        expect(Math.abs(guideLineOf(childItem) - caret)).toBeLessThan(1);
        expect(guideLinesShown(childItem)).toBe(false);
        await userEvent.hover(childItem);
        expect(guideLinesShown(childItem)).toBe(true);
      },
    );
  });

  describe("sort", () => {
    it("should center the icons of the filter and the sort in a narrow pane", async () => {
      await renderExplorer(client, { width: "270px" });
      await expectNarrowToolbar();
    });

    it("should offer the three sorts of ranges", async () => {
      await renderExplorer();
      expect(await openSortMenu("Newest first")).toEqual([
        "Newest first",
        "Oldest first",
        "Name",
      ]);
    });
  });

  describe("stored view", () => {
    it("should save the sort and the layout to the view", async () => {
      const stored = await createTestView(client, {
        name: uniqueName("view"),
        type: "range",
      });
      await renderExplorer(client, { shown: stored });
      fireEvent.click(await screen.findByRole("button", { name: /Newest first/ }));
      fireEvent.click(await screen.findByText("Name"));
      fireEvent.click(screen.getByRole("button", { name: /List/ }));
      await waitFor(async () => {
        const saved = await client.views.retrieve({ key: stored.key });
        if (saved.type !== "range") throw new Error("not a range view");
        expect([saved.sort, saved.layout]).toEqual(["name", "list"]);
      });
    });
  });

  describe("permissions", () => {
    /** @returns a client whose subject may read views but not update them. */
    const createReader = async (): Promise<Synnax> =>
      await createTestClientWithGrants(client, {
        retrieve: [
          ranger.TYPE_RESOURCE_ID,
          view.TYPE_RESOURCE_ID,
          label.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
        ],
        create: [ranger.TYPE_RESOURCE_ID],
      });

    it("should withhold the range writes from a subject with no range grants", async () => {
      const rng = await createRange(uniqueName("read"));
      await renderExplorer(
        await createTestClientWithGrants(client, {
          retrieve: [
            ranger.TYPE_RESOURCE_ID,
            view.TYPE_RESOURCE_ID,
            panel.TYPE_RESOURCE_ID,
          ],
          create: [lineplot.TYPE_RESOURCE_ID],
        }),
      );
      await openMenuOf(rng);
      // The same policy read answers every grant, so Plot shows that it landed.
      await menuItem("Plot");
      expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Start child range" })).toBeNull();
      expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();
    });

    it("should offer the range writes to a subject granted them", async () => {
      const rng = await createRange(uniqueName("write"));
      await renderExplorer(
        await createTestClientWithGrants(client, {
          retrieve: [
            ranger.TYPE_RESOURCE_ID,
            view.TYPE_RESOURCE_ID,
            panel.TYPE_RESOURCE_ID,
          ],
          create: [ranger.TYPE_RESOURCE_ID],
          update: [ranger.TYPE_RESOURCE_ID],
          delete: [ranger.TYPE_RESOURCE_ID],
        }),
      );
      await openMenuOf(rng);
      expect(await menuItem("Rename")).toBeTruthy();
      expect(await menuItem("Start child range")).toBeTruthy();
      expect(await menuItem("Delete")).toBeTruthy();
    });

    it("should hide the create range button from a subject who cannot create ranges", async () => {
      await renderExplorer(
        await createTestClientWithGrants(client, {
          retrieve: [
            ranger.TYPE_RESOURCE_ID,
            view.TYPE_RESOURCE_ID,
            panel.TYPE_RESOURCE_ID,
          ],
          create: [view.TYPE_RESOURCE_ID],
          update: [ranger.TYPE_RESOURCE_ID],
          delete: [ranger.TYPE_RESOURCE_ID],
        }),
      );
      // Both grants answer from one policy read, so this button shows that it landed.
      await screen.findByRole("button", { name: "Create view" });
      expect(screen.queryByRole("button", { name: "Create range" })).toBeNull();
    });

    it("should let a subject who cannot update views sort and lay out all ranges", async () => {
      await renderExplorer(await createReader());
      fireEvent.click(await screen.findByRole("button", { name: /Newest first/ }));
      fireEvent.click(await screen.findByText("Name"));
      fireEvent.click(screen.getByRole("button", { name: /List/ }));
      await waitFor(() => expect(screen.queryByText("Newest first")).toBeNull());
      expect(screen.getByRole("button", { name: /List/ }).className).toContain(
        "lyra--selected",
      );
      expect(screen.getByRole("button", { name: "Filter" })).toBeTruthy();
      expect(screen.getByPlaceholderText("Search ranges...")).toBeTruthy();
    });

    it("should show a stored view read-only to a subject who cannot update views", async () => {
      const { label: lbl, labeled } = await createLabeled(uniqueToken());
      const stored = await createTestView(client, {
        name: uniqueName("view"),
        type: "range",
        where: { labels: [lbl.key] },
      });
      await renderExplorer(await createReader(), { shown: stored });
      await screen.findByText(labeled.name);
      await screen.findByRole("button", { name: "Create range" });
      await act(async () => {});
      expect(screen.getByText("Labels")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Remove Labels filter" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Filter" })).toBeNull();
      expect(screen.getByPlaceholderText("Search ranges...")).toBeTruthy();
      fireEvent.click(screen.getByText("Newest first"));
      expect(screen.queryByText("Oldest first")).toBeNull();
      expect(screen.getByText("Tree")).toBeTruthy();
      expect(screen.queryByText("List")).toBeNull();
    });

    it("should give a reader's labels the room of the labels column", async () => {
      const token = uniqueToken();
      const { labeled } = await createLabeled(token);
      await renderExplorer(await createReader());
      await search(token);
      const item = await findItem(labeled.name);
      expect(
        item.querySelector(".console-range-item__labels > .console-range-item__tags"),
      ).not.toBeNull();
    });
  });
});

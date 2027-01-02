// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  framer,
  group,
  label,
  project,
  ranger,
  resource,
  retention,
  type Synnax,
} from "@synnaxlabs/client";
import {
  createRequestHold,
  createTestClient,
  failRequests,
  holdRequests,
  requestsTo,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { sleep, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { createTestLabel, createTestLabelName } from "@/platform/label/testutil";
import {
  findButton,
  type ModalOpenerHandle,
  renderModalOpener,
  type RenderModalOpenerOptions,
} from "@/platform/modals/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Retention } from "@/platform/retention";
import { createTestSavedData } from "@/platform/saved-data/testutil";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  type Grants,
  pickOption,
  resizePage,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

type Target = Parameters<ReturnType<typeof Retention.useRuleModal>>[0];

/** Opens the dialog, and does not wait for what it reads. */
const show = async (
  target: Target,
  options: RenderModalOpenerOptions = {},
): Promise<ModalOpenerHandle<void>> => {
  // The browser opens at the size of a phone, where the timeline sits below the form.
  await resizePage(1440, 900);
  return await renderModalOpener(Retention.useRuleModal, [target], {
    client,
    ...options,
  });
};

const open = async (
  target: Target,
  options?: RenderModalOpenerOptions,
): Promise<ModalOpenerHandle<void>> => {
  const handle = await show(target, options);
  await screen.findByText(/^Applies to/);
  return handle;
};

const targetOf = ({ key, name }: channel.Channel): Target => ({
  id: channel.resourceID(key),
  name,
});

const createFolder = async (
  prefix = "folder",
): Promise<Target & { id: resource.ID }> => {
  const { key, name } = await client.groups.create({
    name: uniqueName(prefix),
    scope: "channel",
  });
  return { id: group.resourceID(key), name };
};

const rulesOf = async ({ id }: Target): Promise<retention.Rule[]> => {
  const rules = await client.retentionRules.retrieve({});
  return rules.filter(
    ({ target }) =>
      target != null &&
      id != null &&
      resource.idToString(target) === resource.idToString(id),
  );
};

/** Creates a rule that lasts as long as the test. */
const createRule = async (
  { id }: Target,
  init: Omit<retention.CreateInput, "target"> = {},
): Promise<retention.Rule> => {
  const rule = await client.retentionRules.create({ target: id, ...init });
  onTestFinished(async () => await client.retentionRules.delete(rule.key));
  return rule;
};

const findRule = async (target: Target): Promise<retention.Rule> => {
  const rule = await waitFor(async () => {
    const [rule] = await rulesOf(target);
    if (rule == null) throw new Error(`${target.name} has no rule`);
    return rule;
  });
  onTestFinished(async () => await client.retentionRules.delete(rule.key));
  return rule;
};

const AGE = "Delete data older than";
const KEEP = "Time to keep";
const RANGES = "Ranges";

const triggers = (name: string): HTMLElement[] =>
  // The name of a select ends with what it shows.
  screen.getAllByRole("button", { name: new RegExp(`^${name}`) });

const openList = (name: string, nth: number): void => {
  fireEvent.click(triggers(name)[nth]);
};

/** Types a time in the open list. */
const typeTime = async (text: string): Promise<void> => {
  const field = await screen.findByPlaceholderText("Search times...");
  fireEvent.change(field, { target: { value: text } });
};

/** Picks a time or ranges in the nth list with the name. */
const pick = async (name: string, option: string, nth = 0): Promise<void> => {
  openList(name, nth);
  await pickOption(option, name === RANGES ? "Search labels..." : "Search times...");
};

/** Pushes Enter in the search field of the open list. */
const pushEnter = async (search: string): Promise<void> => {
  // The keys follow a new list once its effects run.
  await act(async () => {});
  const field = screen.getByPlaceholderText(search);
  fireEvent.keyDown(field, { key: "Enter" });
  fireEvent.keyUp(field, { key: "Enter" });
};

const isDisabled = (button: HTMLElement): boolean =>
  button.getAttribute("aria-disabled") === "true";

/**
 * Clicks the button as soon as it takes a click, which closes the dialog. The check and
 * the click are one step, because each new preview disables the button for a moment.
 */
const press = async (name: string): Promise<void> => {
  await waitFor(() => {
    const button = findButton(name);
    expect(isDisabled(button)).toBe(false);
    fireEvent.click(button);
  });
  await waitFor(() => expect(screen.queryByText(/^Applies to/)).toBeNull());
};

interface Captured {
  extra: NonNullable<RenderModalOpenerOptions["extra"]>;
  statuses: () => Status.NotificationSpec[];
}

const captureStatuses = (): Captured => {
  let statuses: Status.NotificationSpec[] = [];
  const extra = createElement(CaptureStatuses, {
    onStatuses: (next) => (statuses = next),
  });
  return { extra, statuses: () => statuses };
};

/**
 * Matches the lead, then the time a day after the dialog opened or a day after now. The
 * Core gives a new rule a day from its preview, and a minute or midnight can pass
 * between the open and the preview.
 */
const startsInADay = (lead: string, opened: TimeStamp): RegExp => {
  const names = [opened, TimeStamp.now()].map((from) => {
    const starts = from.add(TimeSpan.DAY);
    const day = Telem.Text.describeDay(starts, opened).toLowerCase();
    return `${day} at ${Telem.Text.formatTime(starts, TimeSpan.MINUTE)}`;
  });
  return new RegExp(`^${lead} (${names.join("|")})`);
};

describe("useRuleModal", () => {
  it("should create a rule that starts in a day and spares each range", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    const { extra, statuses } = captureStatuses();
    const opened = TimeStamp.now();
    await open(target, { extra, clock: () => opened });
    expect(await screen.findByText("Nothing is deleted")).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(true);
    await pick(AGE, "30 days");
    expect(await screen.findByText("160 B")).toBeTruthy();
    await waitFor(() =>
      expect(screen.getByText(startsInADay("will be deleted", opened))).toBeTruthy(),
    );
    await press("Create rule");
    const { keep, keepLonger } = await findRule(target);
    expect(keep?.equals(TimeSpan.days(30))).toBe(true);
    expect(keepLonger).toEqual([{}]);
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "success",
          name: ch.name,
          message: "Saved retention rule",
          description: expect.stringMatching(startsInADay("Starts to delete", opened)),
        }),
      ),
    );
  });

  it("should name the day again when midnight passes", async () => {
    const { ch } = await createTestSavedData(client);
    const began = TimeStamp.now();
    const midnight = Telem.Text.nextMidnight(began);
    let read: TimeStamp | undefined;
    // The dialog opens a second before midnight, however long the setup takes.
    const clock = (): TimeStamp => {
      const now = TimeStamp.now();
      read ??= now;
      return midnight.sub(TimeSpan.SECOND).add(read.span(now));
    };
    await open(targetOf(ch), { clock });
    await pick(AGE, "30 days");
    await waitFor(() => {
      const { textContent } = screen.getByText(/^will be deleted/);
      // The real midnight can pass before the Core gives the rule its day.
      const days = [began, TimeStamp.now()].map((from) =>
        Telem.Text.describeDay(from.add(TimeSpan.DAY), midnight).toLowerCase(),
      );
      expect(textContent).toMatch(
        new RegExp(`^will be deleted (${days.join("|")}) at`),
      );
    });
  });

  describe("when the start passes while the dialog is open", () => {
    // The Core starts a rule a day from now, which is two seconds later by this clock.
    const clock = (): TimeStamp =>
      TimeStamp.now().add(TimeSpan.DAY.sub(TimeSpan.seconds(2)));

    it("should name a new start for a rule that is not saved", async () => {
      const { ch } = await createTestSavedData(client);
      const own = createTestClient();
      const send = spyOnSend(own);
      await open(targetOf(ch), { client: own, clock });
      await pick(AGE, "30 days");
      await waitFor(() =>
        expect(requestsTo(send, "/retention/rule/preview").length).toBeGreaterThan(1),
      );
      expect(await screen.findByText(/^will be deleted \w+ at/)).toBeTruthy();
    });

    it("should say that a saved rule deletes", async () => {
      const { ch } = await createTestSavedData(client);
      const target = targetOf(ch);
      await createRule(target, { keep: TimeSpan.days(30) });
      const starts = TimeStamp.now().add(TimeSpan.DAY);
      await open(target, { clock });
      await waitFor(() => expect(clock().after(starts)).toBe(true));
      expect(
        await screen.findByText("will be deleted in the next 24 hours"),
      ).toBeTruthy();
      expect(screen.getByText("160 B")).toBeTruthy();
    });
  });

  it("should keep data for a time that the user types", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    await open(target);
    await pick(AGE, "45 days");
    await press("Create rule");
    expect((await findRule(target)).keep?.equals(TimeSpan.days(45))).toBe(true);
  });

  it.each([
    ["45", "45 days"],
    ["6 months", "180 days"],
    ["2y", "2 years"],
    ["36h", "36 hours"],
  ])("should read the time %s as %s", async (text, name) => {
    const { ch } = await createTestSavedData(client);
    await open(targetOf(ch));
    openList(AGE, 0);
    await typeTime(text);
    fireEvent.click(await screen.findByRole("option", { name }));
    await waitFor(() => expect(triggers(AGE)[0].textContent).toContain(name));
  });

  it("should not offer a time that is too short for a rule", async () => {
    const { ch } = await createTestSavedData(client);
    await open(targetOf(ch));
    openList(AGE, 0);
    await typeTime("30 minutes");
    expect(await screen.findByText("The shortest time is 1 hour.")).toBeTruthy();
    expect(screen.getByText('No times match "30 minutes"')).toBeTruthy();
  });

  describe("Enter in the list of times", () => {
    const SEARCH = "Search times...";

    /** Types in the open list and pushes Enter, as a user does. */
    const enter = async (text: string): Promise<void> => {
      openList(AGE, 0);
      await typeTime(text);
      await pushEnter(SEARCH);
    };

    it.each([
      ["0 days", "a time of zero"],
      ["0", "a bare zero"],
      ["0 da", "a zero with half a unit"],
      ["80 da", "the end of another time"],
      ["0.5 hours", "less than an hour"],
      ["-30 days", "a negative time"],
      ["days", "a unit with no number"],
      ["soon", "text that is not a time"],
    ])("should keep the time for %s, %s", async (text) => {
      const { ch } = await createTestSavedData(client);
      await open(targetOf(ch));
      await enter(text);
      // The list stays open, so the user sees that nothing was picked.
      expect(screen.getByPlaceholderText(SEARCH)).toBeTruthy();
      expect(triggers(AGE)[0].textContent).toContain("Never");
    });

    it.each([
      ["45", "45 days"],
      ["30 da", "30 days"],
      ["1 hour", "1 hour"],
    ])("should set the time for %s to %s", async (text, name) => {
      const { ch } = await createTestSavedData(client);
      await open(targetOf(ch));
      await enter(text);
      await waitFor(() => expect(triggers(AGE)[0].textContent).toContain(name));
    });

    describe("with a rule above", () => {
      /** Opens the dialog of a channel in a folder whose rule keeps data for days. */
      const openUnder = async (days: number, name = "folder"): Promise<string> => {
        const folder = await createFolder(name);
        const { ch } = await createTestSavedData(client, { group: folder.id.key });
        await createRule(folder, { keep: TimeSpan.days(days) });
        await open(targetOf(ch));
        return `Same as ${folder.name}: ${days} days`;
      };

      it("should not follow it for its time", async () => {
        const above = await openUnder(45);
        openList(AGE, 0);
        await typeTime("45 da");
        expect(screen.getByText('No times match "45 da"')).toBeTruthy();
        await pushEnter(SEARCH);
        expect(screen.getByPlaceholderText(SEARCH)).toBeTruthy();
        expect(triggers(AGE)[0].textContent).toContain(above);
      });

      it("should not follow it for a time in its name", async () => {
        const above = await openUnder(90, "45 day tests");
        openList(AGE, 0);
        await typeTime("45 da");
        expect(screen.getByRole("option", { name: above })).toBeTruthy();
        await pushEnter(SEARCH);
        expect(screen.getByPlaceholderText(SEARCH)).toBeTruthy();
      });

      it("should set the same time as it, then follow it again", async () => {
        const above = await openUnder(30, "30 day tests");
        await enter("30 da");
        await waitFor(() => {
          expect(triggers(AGE)[0].textContent).toContain("30 days");
          expect(triggers(AGE)[0].textContent).not.toContain(above);
        });
        await enter("same");
        await waitFor(() => expect(triggers(AGE)[0].textContent).toContain(above));
      });
    });
  });

  describe("Enter in the list of ranges", () => {
    const SEARCH = "Search labels...";

    const typeLabel = async (text: string): Promise<void> => {
      const field = await screen.findByPlaceholderText(SEARCH);
      fireEvent.change(field, { target: { value: text } });
    };

    const findLabels = async (...names: string[]): Promise<void> =>
      await waitFor(() => {
        const list = within(screen.getByRole("listbox"));
        // The button that creates a label can be an option too.
        const shown = list
          .getAllByRole("option")
          .map(({ textContent }) => textContent)
          .filter((text) => text?.startsWith("Create") !== true);
        expect(shown.sort()).toEqual(names.sort());
      });

    const createLabels = async (...names: string[]): Promise<void> => {
      await Promise.all(
        names.map(async (name) => await createTestLabel(client, { name })),
      );
    };

    /** Waits for the highlight that shows what Enter picks. */
    const findLit = async (name: string): Promise<void> =>
      await waitFor(() => {
        const option = screen.getByRole("option", { name });
        expect(option.classList.contains("lyra--hovered")).toBe(true);
      });

    // The list shows the labels of the older text until the search answers. This label
    // is in no answer, so findLabels cannot take the older list for one.
    beforeEach(async () => await createLabels(uniqueName("coldflow")));

    /** Opens the ranges of an exception for any range. */
    const openRanges = async (user = client): Promise<void> => {
      const { ch } = await createTestSavedData(client);
      const target = targetOf(ch);
      await createRule(target, { keep: TimeSpan.days(30), keepLonger: [{}] });
      await open(target, { client: user });
      // The dialog can open before the rule loads its exceptions.
      await waitFor(() => expect(triggers(RANGES)).toHaveLength(1));
      openList(RANGES, 0);
    };

    const expectKept = (name: string): void => {
      expect(screen.getByPlaceholderText(SEARCH)).toBeTruthy();
      expect(triggers(RANGES)[0].textContent).toContain(name);
    };

    it("should pick the label with exactly that name", async () => {
      const name = uniqueName("hotfire");
      await createLabels(name, `${name} two`);
      await openRanges();
      await typeLabel(name.toUpperCase());
      await findLabels(name, `${name} two`);
      await findLit(name);
      await pushEnter(SEARCH);
      await waitFor(() => expect(screen.queryByPlaceholderText(SEARCH)).toBeNull());
      expect(triggers(RANGES)[0].textContent).toContain(name);
      expect(triggers(RANGES)[0].textContent).not.toContain("two");
    });

    it("should pick the only match", async () => {
      const name = uniqueName("hotfire");
      await createLabels(`${name} two`);
      await openRanges();
      await typeLabel(name);
      await findLit(`${name} two`);
      await pushEnter(SEARCH);
      await waitFor(() =>
        expect(triggers(RANGES)[0].textContent).toContain(`${name} two`),
      );
    });

    it("should pick none of several matches", async () => {
      const name = uniqueName("hotfire");
      await createLabels(`${name} one`, `${name} two`);
      await openRanges();
      await typeLabel(name);
      await findLabels(`${name} one`, `${name} two`);
      await pushEnter(SEARCH);
      expectKept("Any range");
    });

    it("should not pick a label that is only close to the name", async () => {
      const name = uniqueName("hotfire");
      await createLabels(name);
      await openRanges();
      await typeLabel(name.replace("hotfire", "hotwire"));
      await findLabels(name);
      await pushEnter(SEARCH);
      expectKept("Any range");
    });

    it("should not pick another label for one that is taken", async () => {
      const name = uniqueName("hotfire");
      const [one, two] = await Promise.all(
        [name, `${name} two`].map(
          async (name) => await createTestLabel(client, { name }),
        ),
      );
      const { ch } = await createTestSavedData(client);
      const target = targetOf(ch);
      await createRule(target, {
        keep: TimeSpan.days(30),
        keepLonger: [{ label: one.key }, { keep: TimeSpan.days(60) }],
      });
      await open(target);
      const nth = triggers(RANGES).findIndex(({ textContent }) =>
        textContent?.includes("Any range"),
      );
      openList(RANGES, nth);
      await typeLabel(name);
      await findLabels(two.name);
      await pushEnter(SEARCH);
      expect(screen.getByPlaceholderText(SEARCH)).toBeTruthy();
      expect(triggers(RANGES)[nth].textContent).toContain("Any range");
    });

    // The search also finds labels that share only one word with the text, such as the
    // prefix of a label from another browser, so each word of this name is unique.
    const createUnmatchedName = (): string =>
      createTestLabelName(client, uniqueName("static").replace("_", ""));

    /** Waits for the modal that creates the label, which holds none yet. */
    const findCreate = async (name: string): Promise<void> => {
      await waitFor(() => expect(screen.queryByPlaceholderText(SEARCH)).toBeNull());
      expect(await screen.findByDisplayValue(name)).toBeTruthy();
      expect(await client.labels.retrieve({ name: [name] })).toHaveLength(0);
      expect(triggers(RANGES)[0].textContent).toContain("Any range");
    };

    it("should open the modal that creates a label when none matches", async () => {
      const name = createUnmatchedName();
      await openRanges();
      await typeLabel(name);
      await findLit(`Create label "${name}"`);
      await pushEnter(SEARCH);
      await findCreate(name);
    });

    describe("when the search fails", () => {
      /** Types a name and pushes Enter before its search fails. */
      const enterFailing = async (name: string) => {
        await openRanges();
        let fails = true;
        failRequests(
          client,
          (t) => fails && t === "/label/retrieve",
          new Error("down"),
        );
        await typeLabel(name);
        await pushEnter(SEARCH);
        expect(await screen.findByText("Failed to retrieve labels")).toBeTruthy();
        return { recover: () => (fails = false) };
      };

      it("should pick only what the arrow keys light", async () => {
        const name = createUnmatchedName();
        const { recover } = await enterFailing(name);
        await pushEnter(SEARCH);
        expectKept("Any range");
        fireEvent.keyDown(screen.getByPlaceholderText(SEARCH), { key: "ArrowDown" });
        fireEvent.keyUp(screen.getByPlaceholderText(SEARCH), { key: "ArrowDown" });
        await findLit(`Create label "${name}"`);
        await pushEnter(SEARCH);
        recover();
        await findCreate(name);
      });

      it("should forget an earlier Enter when a later answer arrives", async () => {
        const name = uniqueName("static");
        await createLabels(name);
        const { recover } = await enterFailing(name);
        recover();
        // Another reader of the same search shares its answer with the list.
        await client.labels.watch({ searchTerm: name, limit: 50 }).retrieve();
        await findLit(name);
        expectKept("Any range");
      });
    });

    it("should hold Enter for the text typed after a failed search", async () => {
      const name = uniqueName("static");
      await createLabels(name);
      await openRanges();
      let fails = true;
      failRequests(client, (t) => fails && t === "/label/retrieve", new Error("down"));
      await typeLabel("cold");
      expect(await screen.findByText("Failed to retrieve labels")).toBeTruthy();
      fails = false;
      await typeLabel(name);
      await pushEnter(SEARCH);
      await waitFor(() => expect(triggers(RANGES)[0].textContent).toContain(name));
    });

    describe("before the labels of the text arrive", () => {
      /** Pushes Enter for the text while the list still shows the label shown. */
      const enterEarly = async (shown: string, text: string, user = client) => {
        await openRanges(user);
        await typeLabel(shown);
        await findLabels(shown);
        const held = holdRequests(user, "/label/retrieve");
        await typeLabel(text);
        await pushEnter(SEARCH);
        await waitFor(() => expect(held.sent()).toBeGreaterThan(0));
        await findLabels(shown);
        expectKept("Any range");
        return held;
      };

      it("should pick the label of the text once it arrives", async () => {
        const [first, second] = [uniqueName("hotfire"), uniqueName("static")];
        await createLabels(first, second);
        const held = await enterEarly(first, second);
        held.release();
        await waitFor(() => expect(triggers(RANGES)[0].textContent).toContain(second));
        expect(screen.queryByPlaceholderText(SEARCH)).toBeNull();
      });

      it("should pick none when several match", async () => {
        const [first, second] = [uniqueName("hotfire"), uniqueName("static")];
        await createLabels(first, `${second} one`, `${second} two`);
        const held = await enterEarly(first, second);
        held.release();
        await findLabels(`${second} one`, `${second} two`);
        expectKept("Any range");
      });

      it("should open the modal that creates a label when none matches", async () => {
        const [first, name] = [uniqueName("hotfire"), createUnmatchedName()];
        await createLabels(first);
        const held = await enterEarly(first, name);
        held.release();
        await findCreate(name);
        fireEvent.click(screen.getByRole("button", { name: /^Create/ }));
        await waitFor(() => expect(triggers(RANGES)[0].textContent).toContain(name));
      });

      it("should not open that modal when a label is close to the text", async () => {
        const [first, close] = [uniqueName("hotfire"), uniqueName("static")];
        await createLabels(first, close);
        const text = close.replace("static", "statics");
        const held = await enterEarly(first, text);
        held.release();
        await findLabels(close);
        expectKept("Any range");
        expect(screen.getAllByDisplayValue(text)).toHaveLength(1);
      });

      it("should do nothing when none matches and the user cannot create", async () => {
        const [first, name] = [uniqueName("hotfire"), createUnmatchedName()];
        await createLabels(first);
        const user = await createTestClientWithGrants(client, {
          retrieve: [
            channel.TYPE_RESOURCE_ID,
            group.TYPE_RESOURCE_ID,
            label.TYPE_RESOURCE_ID,
            ranger.TYPE_RESOURCE_ID,
            retention.TYPE_RESOURCE_ID,
            framer.TYPE_RESOURCE_ID,
          ],
          update: [retention.TYPE_RESOURCE_ID, channel.TYPE_RESOURCE_ID],
          delete: [framer.TYPE_RESOURCE_ID],
        });
        const held = await enterEarly(first, name, user);
        held.release();
        expect(await screen.findByText(`No labels match "${name}"`)).toBeTruthy();
        expectKept("Any range");
        expect(screen.getAllByDisplayValue(name)).toHaveLength(1);
      });

      it("should pick none when the list closes after Enter", async () => {
        const [first, second] = [uniqueName("hotfire"), uniqueName("static")];
        await createLabels(first, second);
        const held = await enterEarly(first, second);
        openList(RANGES, 0);
        await waitFor(() => expect(screen.queryByPlaceholderText(SEARCH)).toBeNull());
        held.release();
        openList(RANGES, 0);
        await typeLabel(second);
        await findLit(second);
        expectKept("Any range");
      });

      it("should pick none when the text changes after Enter", async () => {
        const [first, second] = [uniqueName("hotfire"), uniqueName("static")];
        await createLabels(first, `${second} one`, `${second} two`);
        const held = await enterEarly(first, second);
        await typeLabel(`${second} two`);
        held.release();
        await findLit(`${second} two`);
        expectKept("Any range");
      });
    });

    it("should pick any range only from the start of a word", async () => {
      await openRanges();
      await typeLabel("ny range");
      await waitFor(() =>
        expect(screen.queryByRole("option", { name: "Any range" })).toBeNull(),
      );
      await typeLabel("any r");
      expect(await screen.findByRole("option", { name: "Any range" })).toBeTruthy();
    });
  });

  it("should name the ranges that lose data without an exception", async () => {
    const { ch, between } = await createTestSavedData(client);
    const { name } = await createTestRange(client, { timeRange: between(3, 5) });
    const target = targetOf(ch);
    await open(target);
    await pick(AGE, "30 days");
    expect(await screen.findByText("Keeps 32 B in 1 range")).toBeTruthy();
    expect(await screen.findByText("128 B")).toBeTruthy();
    expect(screen.getByText("No range loses data.")).toBeTruthy();
    // Any range stays forever, so another exception has nothing to add.
    expect(screen.queryByText("Add exception")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Remove exception" }));
    expect(await screen.findByText("Add exception")).toBeTruthy();
    const heading = await screen.findByText("1 range loses 32 B");
    expect(heading).toBeTruthy();
    expect(screen.getAllByText(name).length).toBeGreaterThan(0);
    expect(await screen.findByText("160 B")).toBeTruthy();
    await press("Create rule");
    expect((await findRule(target)).keepLonger).toEqual([]);
  });

  it("should name no range while the Core keeps its data", async () => {
    const ch = await client.channels.create({
      name: uniqueName("edge"),
      dataType: DataType.FLOAT64,
    });
    const target = targetOf(ch);
    const keep = TimeSpan.days(30);
    await createRule(target, { keep, keepLonger: [] });
    // The Core rounds the limit of the rule down to a full day on its own clock.
    const { starts } = await client.retentionRules.preview({
      target: target.id,
      keep,
      keepLonger: [],
    });
    const limit = starts.sub(keep).truncate(TimeSpan.DAY);
    const time = [1, 2].map((second) => limit.add(TimeSpan.seconds(second)));
    await client.write(time[0], { time, [ch.key]: [1, 2] });
    await createTestRange(client, {
      timeRange: new TimeRange(limit, limit.add(TimeSpan.seconds(3))),
    });
    await open(target);
    expect(await screen.findByText("Nothing to delete")).toBeTruthy();
    expect(screen.getByText("No range loses data.")).toBeTruthy();
  });

  it("should leave out of a range the timestamps that another channel uses", async () => {
    const { ch, at, between } = await createTestSavedData(client);
    const names = [uniqueName("one"), uniqueName("other")];
    const [one, other] = await client.channels.create(
      names.map((name) => ({ name, dataType: ch.dataType })),
    );
    const time = [at(1), at(2), at(3), at(4)];
    await client.write(time[0], {
      time,
      [one.key]: [1, 2, 3, 4],
      [other.key]: [1, 2, 3, 4],
    });
    await createTestRange(client, { timeRange: between(0, 11) });
    await open(targetOf(one));
    await pick(AGE, "30 days");
    fireEvent.click(await screen.findByRole("button", { name: "Remove exception" }));
    expect(await screen.findByText("1 range loses 32 B")).toBeTruthy();
    // The total and the line of the range agree.
    expect(screen.getAllByText("32 B")).toHaveLength(2);
  });

  it("should follow the ranges that lose data while it is open", async () => {
    const { ch, between } = await createTestSavedData(client);
    const target = targetOf(ch);
    await createRule(target, { keep: TimeSpan.days(30), keepLonger: [] });
    await open(target);
    expect(await screen.findByText("No range loses data.")).toBeTruthy();
    const { key } = await createTestRange(client, { timeRange: between(3, 5) });
    expect(await screen.findByText("1 range loses 32 B")).toBeTruthy();
    const name = uniqueName("renamed");
    await client.ranges.rename(key, name);
    // The timeline and the list both name the range.
    await waitFor(() => expect(screen.getAllByText(name)).toHaveLength(2));
  });

  it("should keep the ranges with a label for a time of their own", async () => {
    const [{ ch, between }, tag] = await Promise.all([
      createTestSavedData(client),
      createTestLabel(client),
    ]);
    await Promise.all([
      createTestRange(client, { timeRange: between(2, 5), labels: [tag.key] }),
      createTestRange(client, { timeRange: between(7, 9) }),
    ]);
    const target = targetOf(ch);
    await open(target);
    await pick(AGE, "30 days");
    await pick(RANGES, tag.name);
    expect(await screen.findByText("Keeps 48 B in 1 range")).toBeTruthy();
    expect(await screen.findByText("1 range loses 32 B")).toBeTruthy();
    await pick(KEEP, "80 years");
    await press("Create rule");
    const { keepLonger } = await findRule(target);
    expect(keepLonger).toHaveLength(1);
    expect(keepLonger[0].label).toEqual(tag.key);
    expect(keepLonger[0].keep?.equals(TimeSpan.days(80 * 365))).toBe(true);
  });

  it("should give the ranges to the exception that keeps them longest", async () => {
    const [{ ch, between }, tag] = await Promise.all([
      createTestSavedData(client),
      createTestLabel(client),
    ]);
    await createTestRange(client, { timeRange: between(2, 5), labels: [tag.key] });
    const target = targetOf(ch);
    await createRule(target, {
      keep: TimeSpan.days(30),
      keepLonger: [{ label: tag.key, keep: TimeSpan.days(60) }, {}],
    });
    await open(target);
    expect(await screen.findByText("Keeps 48 B in 1 range")).toBeTruthy();
    expect(
      screen.getByText("Changes nothing. Another exception keeps these ranges longer."),
    ).toBeTruthy();
  });

  it("should say why an exception changes nothing", async () => {
    const [{ ch, between }, tag] = await Promise.all([
      createTestSavedData(client),
      createTestLabel(client),
    ]);
    await createTestRange(client, { timeRange: between(2, 5) });
    await open(targetOf(ch));
    await pick(AGE, "30 days");
    await pick(KEEP, "Keep 7 days");
    expect(
      await screen.findByText("Changes nothing. All data stays this long."),
    ).toBeTruthy();
    await pick(KEEP, "Keep forever");
    await pick(RANGES, tag.name);
    expect(
      await screen.findByText("No range with this label has data here yet."),
    ).toBeTruthy();
  });

  it("should not save an exception until its label is picked", async () => {
    const { name } = await createTestLabel(client, {
      name: `any range ${uniqueToken()}`,
    });
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    await createRule(target, {
      keep: TimeSpan.days(30),
      keepLonger: [{ keep: TimeSpan.days(365) }],
    });
    await open(target);
    fireEvent.click(await screen.findByText("Add exception"));
    expect(
      await screen.findByText("Pick a label. Ranges with it keep their data longer."),
    ).toBeTruthy();
    // The plan of the rest of the rule is in, so only the label holds the button.
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(isDisabled(findButton("Save"))).toBe(true);
    // The other exception has any range, so this one cannot.
    openList(RANGES, 1);
    fireEvent.change(await screen.findByPlaceholderText("Search labels..."), {
      target: { value: "any range" },
    });
    const list = within(screen.getByRole("listbox"));
    expect(await list.findByRole("option", { name })).toBeTruthy();
    expect(list.queryByRole("option", { name: "Any range" })).toBeNull();
  });

  it("should change the rule of the target, and only when the user changes it", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    const { key } = await createRule(target, { keep: TimeSpan.days(90) });
    await open(target);
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(isDisabled(findButton("Save"))).toBe(true);
    await pick(AGE, "180 days");
    await waitFor(() => expect(isDisabled(findButton("Save"))).toBe(false));
    await pick(AGE, "90 days");
    await waitFor(() => expect(isDisabled(findButton("Save"))).toBe(true));
    await pick(AGE, "30 days");
    await press("Save");
    await waitFor(async () => {
      const [rule, ...rest] = await rulesOf(target);
      expect(rest).toHaveLength(0);
      expect(rule.key).toEqual(key);
      expect(rule.keep?.equals(TimeSpan.days(30))).toBe(true);
    });
  });

  it("should remove the rule when nothing above deletes either", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    const { extra, statuses } = captureStatuses();
    await client.retentionRules.create({ target: target.id, keep: TimeSpan.days(90) });
    await open(target, { extra });
    await pick(AGE, "Never");
    expect(
      await screen.findByText(
        "Removes the rule. The Core then keeps all of this data.",
      ),
    ).toBeTruthy();
    await press("Remove rule");
    await waitFor(async () => expect(await rulesOf(target)).toHaveLength(0));
    await waitFor(() =>
      expect(statuses().map(({ message }) => message)).toContain(
        "Removed retention rule",
      ),
    );
  });

  it("should follow the rule of the folder until the channel gets its own", async () => {
    const folder = await createFolder();
    const { ch } = await createTestSavedData(client, { group: folder.id.key });
    await createRule(folder, { keep: TimeSpan.days(90) });
    const target = targetOf(ch);
    await open(target);
    const [age] = triggers(AGE);
    expect(age.textContent).toContain(`Same as ${folder.name}: 90 days`);
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(true);
    // Never would leave the channel without a rule, and the folder's would delete.
    await pick(AGE, "Never");
    expect(
      await screen.findByText(
        `Keeps all of this data. The rule of ${folder.name} does not apply here.`,
      ),
    ).toBeTruthy();
    await press("Create rule");
    expect((await findRule(target)).keep).toBeUndefined();
  });

  it("should go to the rule of the folder that the channel follows", async () => {
    const folder = await createFolder();
    const { ch } = await createTestSavedData(client, { group: folder.id.key });
    await createTestSavedData(client, { group: folder.id.key });
    await createRule(folder, { keep: TimeSpan.days(90) });
    await open(targetOf(ch));
    fireEvent.click(await screen.findByText(`Open the rule of ${folder.name}`));
    expect(await screen.findByText("Applies to 2 channels.")).toBeTruthy();
    expect(screen.queryByText(`Open the rule of ${folder.name}`)).toBeNull();
    await pick(AGE, "1 year");
    await press("Save");
    expect((await findRule(folder)).keep).toEqual(TimeSpan.days(365));
    expect(await rulesOf(targetOf(ch))).toEqual([]);
  });

  it("should not leave a change behind for the rule of the folder", async () => {
    const folder = await createFolder();
    const { ch } = await createTestSavedData(client, { group: folder.id.key });
    await createRule(folder, { keep: TimeSpan.days(90) });
    await open(targetOf(ch));
    await screen.findByText(`Open the rule of ${folder.name}`);
    await pick(AGE, "1 year");
    await waitFor(() =>
      expect(screen.queryByText(`Open the rule of ${folder.name}`)).toBeNull(),
    );
  });

  it("should follow the rule of the project that holds the channel", async () => {
    const { key, name } = await client.projects.create({ name: uniqueName("project") });
    const { ch } = await createTestSavedData(client, { project: key });
    await createRule(
      { id: project.resourceID(key), name },
      { keep: TimeSpan.days(90) },
    );
    await open(targetOf(ch));
    expect(triggers(AGE)[0].textContent).toContain(`Same as ${name}: 90 days`);
    expect(await screen.findByText("160 B")).toBeTruthy();
  });

  it("should keep an open list when a project gets a rule from elsewhere", async () => {
    const other = createTestClient();
    const { key, name } = await other.projects.create({ name: uniqueName("project") });
    const { ch } = await createTestSavedData(client, { project: key });
    await open(targetOf(ch));
    openList(AGE, 0);
    const field = await screen.findByPlaceholderText("Search times...");
    const rule = await other.retentionRules.create({
      target: project.resourceID(key),
      keep: TimeSpan.days(90),
    });
    onTestFinished(async () => await other.retentionRules.delete(rule.key));
    // Both the closed select and the option in its list name the rule.
    await waitFor(() =>
      expect(screen.getAllByText(`Same as ${name}: 90 days`)).toHaveLength(2),
    );
    expect(field.isConnected).toBe(true);
  });

  it("should keep the timeline when a channel inside gets a rule from elsewhere", async () => {
    const folder = await createFolder();
    const [{ ch }] = await Promise.all([
      createTestSavedData(client, { group: folder.id.key }),
      createTestSavedData(client, { group: folder.id.key }),
    ]);
    await open(folder);
    await screen.findByText(/^Saved data per/);
    const surface = screen.getByRole("group", { name: "Saved data over time" });
    await createRule(targetOf(ch));
    expect(
      await screen.findByText(`Applies to 1 channel. ${ch.name} has its own rule.`),
    ).toBeTruthy();
    await pick(AGE, "30 days");
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(surface.isConnected).toBe(true);
  });

  it("should follow the size that the next pass deletes while it is open", async () => {
    const folder = await createFolder();
    const [{ between }, { ch }] = await Promise.all([
      createTestSavedData(client, { group: folder.id.key }),
      createTestSavedData(client, { group: folder.id.key }),
    ]);
    await open(folder);
    await pick(AGE, "30 days");
    expect(await screen.findByText("320 B")).toBeTruthy();
    await createRule(targetOf(ch));
    expect(await screen.findByText("160 B")).toBeTruthy();
    await createTestRange(client, { timeRange: between(3, 5) });
    expect(await screen.findByText("128 B")).toBeTruthy();
  });

  it("should show the size after a range changes once the Core saves it", async () => {
    const { ch, between } = await createTestSavedData(client);
    const range = await createTestRange(client, { timeRange: between(3, 5) });
    const hold = createRequestHold((t) => t.endsWith("/range/dispatch"));
    const previewed = vi.fn();
    const slow = createTestClient({
      middleware: [
        hold.middleware,
        async (ctx, next) => {
          const res = await next(ctx);
          if (ctx.target.endsWith("/retention/rule/preview")) previewed();
          return res;
        },
      ],
    });
    await open(targetOf(ch), { client: slow });
    await pick(AGE, "30 days");
    expect(await screen.findByText("128 B")).toBeTruthy();
    hold.engage();
    previewed.mockClear();
    const resized = slow.ranges.setTimeRange(range.key, between(3, 7));
    // The dialog reads the size that the Core held before.
    await waitFor(() => expect(previewed).toHaveBeenCalled());
    hold.release();
    await resized;
    expect(await screen.findByText("96 B")).toBeTruthy();
  });

  it("should follow a change to the rule of the folder that the user picked", async () => {
    const folder = await createFolder();
    const { ch } = await createTestSavedData(client, { group: folder.id.key });
    const { key } = await createRule(folder, { keep: TimeSpan.days(90) });
    const target = targetOf(ch);
    await createRule(target);
    await open(target);
    await pick(AGE, `Same as ${folder.name}`);
    expect(await screen.findByText(/gets older than 90 days\.$/)).toBeTruthy();
    const other = createTestClient();
    await other.retentionRules.retrieve({ key });
    await other.retentionRules.dispatch(
      key,
      retention.set({ path: ["keep"], value: Number(TimeSpan.days(60).valueOf()) }),
    );
    expect(await screen.findByText(/gets older than 60 days\.$/)).toBeTruthy();
  });

  it("should go back to the rule of the folder", async () => {
    const folder = await createFolder();
    const { ch } = await createTestSavedData(client, { group: folder.id.key });
    await createRule(folder, { keep: TimeSpan.days(90) });
    const target = targetOf(ch);
    await client.retentionRules.create({ target: target.id });
    await open(target);
    await pick(AGE, `Same as ${folder.name}`);
    expect(await screen.findByText("160 B")).toBeTruthy();
    await press("Remove rule");
    await waitFor(async () => expect(await rulesOf(target)).toHaveLength(0));
    expect(await rulesOf(folder)).toHaveLength(1);
  });

  it("should leave out the channels inside that have a rule of their own", async () => {
    const folder = await createFolder();
    const [{ ch }] = await Promise.all([
      createTestSavedData(client, { group: folder.id.key }),
      createTestSavedData(client, { group: folder.id.key }),
    ]);
    await createRule(targetOf(ch), { keep: TimeSpan.days(90) });
    await open(folder);
    expect(
      screen.getByText(`Applies to 1 channel. ${ch.name} has its own rule.`),
    ).toBeTruthy();
    await pick(AGE, "30 days");
    expect(await screen.findByText("160 B")).toBeTruthy();
  });

  it("should show a change to the rule from elsewhere", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    const { key } = await createRule(target, { keep: TimeSpan.days(90) });
    await open(target);
    expect(triggers(AGE)[0].textContent).toContain("90 days");
    const other = createTestClient();
    await other.retentionRules.retrieve({ key });
    await other.retentionRules.dispatch(
      key,
      retention.set({ path: ["keep"], value: Number(TimeSpan.days(60).valueOf()) }),
    );
    await waitFor(() => expect(triggers(AGE)[0].textContent).toContain("60 days"));
    expect(isDisabled(findButton("Save"))).toBe(true);
  });

  it("should offer to remove a rule that keeps all data only once it changes", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    await createRule(target);
    await open(target);
    expect(await screen.findByText("Keeps all of this data.")).toBeTruthy();
    expect(isDisabled(findButton("Save"))).toBe(true);
    await pick(AGE, "30 days");
    await pick(AGE, "Never");
    await press("Remove rule");
    await waitFor(async () => expect(await rulesOf(target)).toHaveLength(0));
  });

  it("should say that the channels hold no data, and still make a rule", async () => {
    const ch = await client.channels.create({
      name: uniqueName("empty"),
      dataType: "float64",
    });
    const target = targetOf(ch);
    await open(target);
    expect(
      await screen.findByText("These channels have no saved data yet"),
    ).toBeTruthy();
    await pick(AGE, "30 days");
    expect(await screen.findByText("No saved data yet.")).toBeTruthy();
    await press("Create rule");
    expect((await findRule(target)).keep?.equals(TimeSpan.days(30))).toBe(true);
  });

  it("should not save a rule that the Core could not preview", async () => {
    const { ch } = await createTestSavedData(client);
    let fails = true;
    failRequests(
      client,
      (target) => fails && target === "/retention/rule/preview",
      new Error("the records are gone"),
    );
    await open(targetOf(ch));
    await pick(AGE, "30 days");
    expect(await screen.findByText("Failed to preview the rule")).toBeTruthy();
    expect(screen.getByText("The records are gone")).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(true);
    fails = false;
    fireEvent.click(findButton("Try again"));
    await waitFor(() => expect(isDisabled(findButton("Create rule"))).toBe(false));
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(screen.queryByText("Failed to preview the rule")).toBeNull();
  });

  it("should say why it cannot read the saved data, and read again", async () => {
    const { ch } = await createTestSavedData(client);
    let fails = true;
    failRequests(
      client,
      (target) => fails && target === "/frame/disk-usage",
      new Error("the disk is gone"),
    );
    await open(targetOf(ch));
    expect(await screen.findByText("Failed to read the saved data")).toBeTruthy();
    fails = false;
    fireEvent.click(findButton("Try again"));
    expect(await screen.findByText(/^Saved data per/)).toBeTruthy();
    expect(screen.queryByText("Failed to read the saved data")).toBeNull();
  });

  it.each([
    ["the retention rules", "/retention/rule/retrieve"],
    ["the saved data", "/range/retrieve"],
  ])(
    "should say why it cannot read %s, which it reads again alone",
    async (what, target) => {
      const { ch } = await createTestSavedData(client);
      // Another client can hold an answer from an earlier spec.
      const own = createTestClient();
      failRequests(own, target, new Error("the records are gone"));
      await show(targetOf(ch), { client: own });
      expect(await screen.findByText(`Failed to read ${what}`)).toBeTruthy();
      expect(screen.getByText(/the records are gone$/)).toBeTruthy();
      expect(screen.queryByText("Try again")).toBeNull();
    },
  );

  it("should say that it failed to save the rule", async () => {
    const { ch } = await createTestSavedData(client);
    const { extra, statuses } = captureStatuses();
    failRequests(client, "/retention/rule/create", new Error("disk gone"));
    await open(targetOf(ch), { extra });
    await pick(AGE, "30 days");
    await press("Create rule");
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: ch.name,
          message: "Failed to save retention rule",
        }),
      ),
    );
  });

  it("should show the rule to a user who may not change it", async () => {
    const [{ ch, between }, tag] = await Promise.all([
      createTestSavedData(client),
      createTestLabel(client),
    ]);
    await createTestRange(client, { timeRange: between(3, 5), labels: [tag.key] });
    const target = targetOf(ch);
    await createRule(target, {
      keep: TimeSpan.days(90),
      keepLonger: [{ label: tag.key }],
    });
    const reader = await createTestClientWithGrants(client, {
      retrieve: [
        channel.TYPE_RESOURCE_ID,
        group.TYPE_RESOURCE_ID,
        label.TYPE_RESOURCE_ID,
        ranger.TYPE_RESOURCE_ID,
        retention.TYPE_RESOURCE_ID,
        framer.TYPE_RESOURCE_ID,
      ],
      // A rule deletes data, so the right to make rules alone is not enough.
      create: [retention.TYPE_RESOURCE_ID],
    });
    await open(target, { client: reader });
    expect(await screen.findByText("Keeps 32 B in 1 range")).toBeTruthy();
    expect(await screen.findByText("128 B")).toBeTruthy();
    expect(screen.getByText("will be deleted in the next 24 hours")).toBeTruthy();
    expect(findButton("Close")).toBeTruthy();
    expect(screen.queryByText("Save")).toBeNull();
    expect(screen.queryByText("Add exception")).toBeNull();
    expect(screen.queryByText("Failed to preview the rule")).toBeNull();
  });

  describe("access", () => {
    const READS = [
      channel.TYPE_RESOURCE_ID,
      group.TYPE_RESOURCE_ID,
      label.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
      ranger.TYPE_RESOURCE_ID,
      retention.TYPE_RESOURCE_ID,
      framer.TYPE_RESOURCE_ID,
    ];

    const createSubject = async (grants: Grants): Promise<Synnax> =>
      await createTestClientWithGrants(client, { retrieve: READS, ...grants });

    const createChannel = async (): Promise<Target & { id: resource.ID }> => {
      const { ch } = await createTestSavedData(client);
      return { id: channel.resourceID(ch.key), name: ch.name };
    };

    it("should let a user create a rule with only the rights that it needs", async () => {
      const target = await createChannel();
      const user = await createSubject({
        create: [retention.TYPE_RESOURCE_ID],
        update: [target.id],
        delete: [framer.resourceID(target.id.key)],
      });
      await open(target, { client: user });
      await pick(AGE, "30 days");
      await press("Create rule");
      expect((await findRule(target)).keep?.equals(TimeSpan.days(30))).toBe(true);
    });

    it("should let a user change a rule that the user may not remove", async () => {
      const target = await createChannel();
      const { key } = await createRule(target, { keep: TimeSpan.days(90) });
      const user = await createSubject({
        update: [retention.resourceID(key)],
        delete: [framer.resourceID(target.id.key)],
      });
      await open(target, { client: user });
      await pick(AGE, "Never");
      const remove = findButton("Remove rule");
      expect(isDisabled(remove)).toBe(true);
      fireEvent.pointerEnter(remove);
      expect(await screen.findByText("Your role cannot remove this rule")).toBeTruthy();
      await pick(AGE, "30 days");
      await press("Save");
      await waitFor(async () => {
        const { keep } = await client.retentionRules.retrieve({ key });
        expect(keep?.equals(TimeSpan.days(30))).toBe(true);
      });
    });

    it("should let a user remove a rule that the user may not change", async () => {
      const target = await createChannel();
      const { key } = await createRule(target, { keep: TimeSpan.days(90) });
      const user = await createSubject({
        update: [target.id],
        delete: [framer.resourceID(target.id.key), retention.resourceID(key)],
      });
      await open(target, { client: user });
      await pick(AGE, "30 days");
      expect(await screen.findByText("160 B")).toBeTruthy();
      expect(isDisabled(findButton("Save"))).toBe(true);
      await pick(AGE, "Never");
      await press("Remove rule");
      await waitFor(async () => expect(await rulesOf(target)).toHaveLength(0));
    });

    it("should only show no rule to a user who may not update the channel", async () => {
      const target = await createChannel();
      const user = await createSubject({
        create: [retention.TYPE_RESOURCE_ID],
        delete: [framer.TYPE_RESOURCE_ID],
      });
      await open(target, { client: user });
      expect(findButton("Close")).toBeTruthy();
      expect(screen.queryByText("Create rule")).toBeNull();
    });

    it("should not remove a rule for a user who may not update the channel", async () => {
      const target = await createChannel();
      const { key } = await createRule(target, { keep: TimeSpan.days(90) });
      const rule = retention.resourceID(key);
      const user = await createSubject({
        update: [rule],
        delete: [framer.TYPE_RESOURCE_ID, rule],
      });
      await open(target, { client: user });
      await pick(AGE, "Never");
      expect(isDisabled(findButton("Remove rule"))).toBe(true);
    });

    it("should only show a rule to a user who may just create rules", async () => {
      const target = await createChannel();
      await createRule(target, { keep: TimeSpan.days(90) });
      const user = await createSubject({
        create: [retention.TYPE_RESOURCE_ID],
        update: [target.id],
        delete: [framer.TYPE_RESOURCE_ID],
      });
      await open(target, { client: user });
      expect(findButton("Close")).toBeTruthy();
      expect(screen.queryByText("Save")).toBeNull();
    });
  });

  describe("timeline", () => {
    const POINTER = { pointerId: 1, button: 0 };

    interface Limit {
      /** Presses the limit, and moves it to the part of the width without a release. */
      hold: (to: number) => void;
      move: (to: number) => void;
      release: (at: number) => void;
      /** Drags the limit to each part of the width from the left, in order. */
      drag: (...parts: number[]) => void;
    }

    /** Creates a channel with 11 samples that many days apart, the last of them now. */
    const createHistory = async (group?: group.Key, days = 10): Promise<Target> => {
      const ch = await client.channels.create({
        name: uniqueName("history"),
        dataType: "float64",
        group,
      });
      const now = TimeStamp.now();
      const time = Array.from({ length: 11 }, (_, i) =>
        now.sub(TimeSpan.days((10 - i) * days)),
      );
      await client.write(time[0], { time, [ch.key]: time.map((_, i) => i) });
      return targetOf(ch);
    };

    const findSurface = async (): Promise<HTMLElement> => {
      await screen.findByText(/^Saved data per/);
      return screen.getByRole("group", { name: "Saved data over time" });
    };

    /** Finds the oldest limit as a user does: the pointer goes over it. */
    const findLimit = async (): Promise<Limit> => {
      const surface = await findSurface();
      const { left, top, width, height } = surface.getBoundingClientRect();
      const at = (part: number) => ({
        ...POINTER,
        clientX: left + width * part,
        clientY: top + height / 2,
      });
      for (let part = 0; part < 1; part += 0.005) {
        fireEvent.pointerMove(surface, at(part));
        if (screen.queryByText("Drag to change") == null) continue;
        const move = (to: number): void => void fireEvent.pointerMove(surface, at(to));
        const release = (to: number): void => void fireEvent.pointerUp(surface, at(to));
        const hold = (to: number): void => {
          fireEvent.pointerDown(surface, at(part));
          move((part + to) / 2);
          move(to);
        };
        return {
          hold,
          move,
          release,
          drag: (...parts) => {
            hold(parts[0]);
            parts.slice(1).forEach(move);
            release(parts[parts.length - 1]);
          },
        };
      }
      throw new Error("the timeline shows no limit");
    };

    it("should set the time that the user drags the limit to", async () => {
      const target = await createHistory();
      const { key } = await createRule(target, { keep: TimeSpan.days(50) });
      await open(target);
      const { drag } = await findLimit();
      drag(0.8);
      const shown = await waitFor(() => {
        const days = Number(/^(\d+) days/.exec(triggers(AGE)[0].textContent)?.[1]);
        expect(days).toBeLessThan(50);
        return days;
      });
      await press("Save");
      await waitFor(async () => {
        const { keep } = await client.retentionRules.retrieve({ key });
        expect(keep?.equals(TimeSpan.days(shown))).toBe(true);
      });
    });

    describe("when the data changes while the user holds a limit", () => {
      /** Creates a range that holds only data that is years older than the rest. */
      const createOldRange = async (): Promise<ranger.Range> => {
        const now = TimeStamp.now();
        return await createTestRange(client, {
          timeRange: new TimeRange(
            now.sub(TimeSpan.days(950)),
            now.sub(TimeSpan.days(850)),
          ),
        });
      };

      /** Holds the limit still during the change, and expects that time to be saved. */
      const expectHeld = async (
        rule: retention.Rule,
        change: () => Promise<void>,
      ): Promise<void> => {
        const { hold, move, release } = await findLimit();
        hold(0.7);
        const daysShown = (): number =>
          Number(/^(\d+) days/.exec(triggers(AGE)[0].textContent)?.[1]);
        await waitFor(() => expect(daysShown()).toBeLessThan(rule.keep?.days ?? 0));
        const shown = daysShown();
        await change();
        // Frames enough to move a view that did not stop.
        for (let i = 0; i < 5; i++)
          await new Promise((resolve) => requestAnimationFrame(resolve));
        move(0.7);
        release(0.7);
        await press("Save");
        await waitFor(async () => {
          const { keep } = await client.retentionRules.retrieve({ key: rule.key });
          expect(keep?.days).not.toBe(rule.keep?.days);
          expect(keep?.days).toBe(shown);
        });
      };

      it("should save the time that the user chose when old data goes", async () => {
        const folder = await createFolder();
        await createHistory(folder.id.key);
        const old = await createHistory(folder.id.key, 100);
        const range = await createOldRange();
        const rule = await createRule(folder, {
          keep: TimeSpan.days(600),
          keepLonger: [],
        });
        await open(folder);
        // The dialog lists the range once it reads the old data.
        await screen.findAllByText(range.name);
        await expectHeld(rule, async () => {
          await client.channels.delete(`${folder.name}.${old.name}`);
          await waitFor(() =>
            expect(screen.queryAllByText(range.name)).toHaveLength(0),
          );
        });
      });

      it("should save the time that the user chose when old data comes", async () => {
        const folder = await createFolder();
        await createHistory(folder.id.key);
        const old = await createHistory(undefined, 100);
        const range = await createOldRange();
        const rule = await createRule(folder, {
          keep: TimeSpan.days(50),
          keepLonger: [],
        });
        await open(folder);
        await expectHeld(rule, async () => {
          // The dialog reads the data of a channel once, when it joins the folder.
          const { key } = await client.channels.retrieve(old.name);
          await client.channels.setGroup(key, folder.id.key);
          await screen.findAllByText(range.name);
        });
      });
    });

    it("should set only the time of the exception whose limit the user drags", async () => {
      const target = await createHistory();
      const { key } = await createRule(target, {
        keep: TimeSpan.days(30),
        keepLonger: [{ keep: TimeSpan.days(60) }],
      });
      await open(target);
      const { drag } = await findLimit();
      drag(0.1);
      const shown = await waitFor(() => {
        const [select] = triggers(KEEP);
        const days = Number(/Keep (\d+) days/.exec(select.textContent)?.[1]);
        expect(days).toBeGreaterThan(60);
        return days;
      });
      await press("Save");
      await waitFor(async () => {
        const { keep, keepLonger } = await client.retentionRules.retrieve({ key });
        expect(keepLonger[0].keep?.equals(TimeSpan.days(shown))).toBe(true);
        expect(keep?.equals(TimeSpan.days(30))).toBe(true);
      });
    });

    it("should name what the rule does to each stretch of data", async () => {
      const target = await createHistory();
      const now = TimeStamp.now();
      const { name } = await createTestRange(client, {
        timeRange: new TimeRange(
          now.sub(TimeSpan.days(95)),
          now.sub(TimeSpan.days(75)),
        ),
      });
      await createRule(target, { keep: TimeSpan.days(50), keepLonger: [{}] });
      await open(target);
      expect(await screen.findByText("Will be deleted")).toBeTruthy();
      expect(screen.getByText("Newer than 50 days")).toBeTruthy();
      expect(screen.getByText("Any range, kept forever")).toBeTruthy();

      const surface = await findSurface();
      const over = (el: HTMLElement, part: number) => {
        const { left, top, width, height } = el.getBoundingClientRect();
        fireEvent.pointerMove(surface, {
          ...POINTER,
          clientX: left + width * part,
          clientY: top + height / 2,
        });
      };
      // The card at the pointer says it again, for the range or the bar there.
      over(screen.getByText(name), 0.5);
      expect(await screen.findAllByText("Any range, kept forever")).toHaveLength(2);
      const card = /^Will be deleted: \d+ B$/;
      for (let part = 0; part < 1 && screen.queryByText(card) == null; part += 0.005)
        over(surface, part);
      expect(screen.getByText(card)).toBeTruthy();
    });

    it("should say that no data is old enough to delete", async () => {
      const target = await createHistory();
      await open(target);
      await pick(AGE, "180 days");
      expect(await screen.findByText("Nothing to delete")).toBeTruthy();
      expect(screen.getByText("All of the saved data stays for now.")).toBeTruthy();
    });

    it("should zoom with the wheel, and not scroll the page", async () => {
      await open(await createHistory());
      const surface = await findSurface();
      const { left, width } = surface.getBoundingClientRect();
      const step = screen.getByText(/^Saved data per/).textContent;
      const scrolls = fireEvent.wheel(surface, {
        clientX: left + width / 2,
        deltaY: -500,
      });
      expect(scrolls).toBe(false);
      await waitFor(() =>
        expect(screen.getByText(/^Saved data per/).textContent).not.toEqual(step),
      );
    });

    it("should stay zoomed in when the user changes the rule", async () => {
      await open(await createHistory());
      await pick(AGE, "90 days");
      expect(await screen.findByText("32 B")).toBeTruthy();
      const surface = await findSurface();
      const { left, width } = surface.getBoundingClientRect();
      fireEvent.wheel(surface, { clientX: left + width / 2, deltaY: -500 });
      const step = await waitFor(() => {
        const { textContent } = screen.getByText(/^Saved data per/);
        expect(textContent).not.toContain("day");
        return textContent;
      });
      await pick(AGE, "60 days");
      expect(await screen.findByText("80 B")).toBeTruthy();
      // A zoom back to all the time would take a moment to show.
      await sleep.sleep(TimeSpan.milliseconds(500));
      expect(screen.getByText(/^Saved data per/).textContent).toEqual(step);
    });

    it("should remove the rule past the oldest sample, as Never does", async () => {
      const target = await createHistory();
      await createRule(target, { keep: TimeSpan.days(50) });
      await open(target);
      const { drag } = await findLimit();
      drag(0);
      expect(await screen.findByText("Nothing is deleted")).toBeTruthy();
      expect(triggers(AGE)[0].textContent).toContain("Never");
      await press("Remove rule");
      await waitFor(async () => expect(await rulesOf(target)).toHaveLength(0));
    });

    it("should let the user drag past the oldest sample and back", async () => {
      const target = await createHistory();
      await createRule(target, { keep: TimeSpan.days(50), keepLonger: [{}] });
      await open(target);
      const { drag } = await findLimit();
      drag(0, 0.8);
      await waitFor(() => {
        const days = Number(/^(\d+) days/.exec(triggers(AGE)[0].textContent)?.[1]);
        expect(days).toBeLessThan(50);
      });
      // The exceptions outlive the moment with no rule.
      expect(triggers(RANGES)[0].textContent).toContain("Any range");
    });

    it("should not move the limit of the rule that the channel follows", async () => {
      const folder = await createFolder();
      const target = await createHistory(folder.id.key);
      await createRule(folder, { keep: TimeSpan.days(50) });
      await open(target);
      await expect(findLimit()).rejects.toThrow("the timeline shows no limit");
    });
  });
});

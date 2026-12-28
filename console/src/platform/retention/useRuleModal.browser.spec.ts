// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  framer,
  group,
  label,
  ranger,
  resource,
  retention,
} from "@synnaxlabs/client";
import { createTestClient, failRequests } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { createTestLabel } from "@/platform/label/testutil";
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
  pickOption,
  resizePage,
} from "@/testutil";

const client = createTestClient();

type Target = Parameters<ReturnType<typeof Retention.useRuleModal>>[0];

const open = async (
  target: Target,
  options: RenderModalOpenerOptions = {},
): Promise<ModalOpenerHandle<void>> => {
  // The browser opens at the size of a phone, where the timeline sits below the form.
  await resizePage(1440, 900);
  const handle = await renderModalOpener(Retention.useRuleModal, [target], {
    client,
    ...options,
  });
  await screen.findByText(/^Applies to/);
  return handle;
};

const targetOf = ({ key, name }: channel.Channel): Target => ({
  id: channel.resourceID(key),
  name,
});

const createFolder = async (): Promise<Target & { id: resource.ID }> => {
  const { key, name } = await client.groups.create({
    name: uniqueName("folder"),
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

/** Picks a time or ranges in the nth list with the name. */
const pick = async (name: string, option: string, nth = 0): Promise<void> => {
  openList(name, nth);
  await pickOption(option, name === RANGES ? "Search labels..." : "Search times...");
};

const isDisabled = (button: HTMLElement): boolean =>
  button.getAttribute("aria-disabled") === "true";

/** Waits until the button takes a click, then clicks it, which closes the dialog. */
const press = async (name: string): Promise<void> => {
  const button = await waitFor(() => {
    const found = findButton(name);
    expect(isDisabled(found)).toBe(false);
    return found;
  });
  await act(async () => {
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

describe("useRuleModal", () => {
  it("should create a rule that starts in a day and spares each range", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    const { extra, statuses } = captureStatuses();
    await open(target, { extra });
    expect(await screen.findByText("Nothing is deleted")).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(true);
    await pick(AGE, "30 days");
    expect(await screen.findByText("160 B")).toBeTruthy();
    expect(await screen.findByText(/^will be deleted tomorrow at/)).toBeTruthy();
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
          description: expect.stringMatching(/^Starts to delete tomorrow at/),
        }),
      ),
    );
  });

  it("should keep data for a time that the user types", async () => {
    const { ch } = await createTestSavedData(client);
    const target = targetOf(ch);
    await open(target);
    await pick(AGE, "45 days");
    await press("Create rule");
    expect((await findRule(target)).keep?.equals(TimeSpan.days(45))).toBe(true);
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
    fireEvent.click(screen.getByRole("button", { name: "Remove exception" }));
    const heading = await screen.findByText("1 range loses 32 B");
    expect(heading).toBeTruthy();
    expect(screen.getAllByText(name).length).toBeGreaterThan(0);
    expect(await screen.findByText("160 B")).toBeTruthy();
    await press("Create rule");
    expect((await findRule(target)).keepLonger).toEqual([]);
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

  it("should not save an exception until its label is picked", async () => {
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
    await waitFor(() =>
      expect(within(screen.getByRole("listbox")).queryAllByRole("option")).toHaveLength(
        0,
      ),
    );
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
    expect(screen.getByText("the records are gone")).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(true);
    fails = false;
    fireEvent.click(findButton("Try again"));
    expect(await screen.findByText(/^will be deleted tomorrow at/)).toBeTruthy();
    expect(isDisabled(findButton("Create rule"))).toBe(false);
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
    expect(findButton("Close")).toBeTruthy();
    expect(screen.queryByText("Save")).toBeNull();
    expect(screen.queryByText("Add exception")).toBeNull();
    expect(screen.queryByText("Failed to preview the rule")).toBeNull();
  });

  describe("timeline", () => {
    const POINTER = { pointerId: 1, button: 0 };

    interface Limit {
      /** Drags the limit to the part of the width from the left. */
      drag: (part: number) => void;
    }

    /** Creates a channel with a sample every 10 days in the last 100 days. */
    const createHistory = async (group?: group.Key): Promise<Target> => {
      const ch = await client.channels.create({
        name: uniqueName("history"),
        dataType: "float64",
        group,
      });
      const now = TimeStamp.now();
      const time = Array.from({ length: 11 }, (_, i) =>
        now.sub(TimeSpan.days(100 - i * 10)),
      );
      await client.write(time[0], { time, [ch.key]: time.map((_, i) => i) });
      return targetOf(ch);
    };

    /** Finds the limit as a user does: the pointer goes over it, and it says so. */
    const findLimit = async (): Promise<Limit> => {
      await screen.findByText(/^Saved data per/);
      const surface = screen.getByRole("group", { name: "Saved data over time" });
      const { left, top, width, height } = surface.getBoundingClientRect();
      const at = (part: number) => ({
        ...POINTER,
        clientX: left + width * part,
        clientY: top + height / 2,
      });
      for (let part = 0; part < 1; part += 0.005) {
        fireEvent.pointerMove(surface, at(part));
        if (screen.queryByText("Drag to change") == null) continue;
        return {
          drag: (to) => {
            fireEvent.pointerDown(surface, at(part));
            fireEvent.pointerMove(surface, at((part + to) / 2));
            fireEvent.pointerMove(surface, at(to));
            fireEvent.pointerUp(surface, at(to));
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

    it("should keep the data for good past the oldest sample", async () => {
      const target = await createHistory();
      await createRule(target, { keep: TimeSpan.days(50) });
      await open(target);
      const { drag } = await findLimit();
      drag(0);
      expect(await screen.findByText("Nothing is deleted")).toBeTruthy();
      expect(triggers(AGE)[0].textContent).toContain("Never");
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

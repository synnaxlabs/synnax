// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, type resource, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan, Timestamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, type Mock, vi } from "vitest";

import type { Notifications } from "@/platform/notifications";
import { renderForward, settleWrites } from "@/platform/notifications/testutil";

const client = createTestClient();

const createOwner = async (): Promise<resource.ID> => {
  const { key } = await client.channels.create({
    name: uniqueName("owner"),
    dataType: DataType.FLOAT32,
    virtual: true,
  });
  return channel.resourceID(key);
};

interface Written {
  key: status.Key;
  message: string;
}

// One write per status: the Core keeps only the last status of a key in one write. A
// status with no key and no owner gets an owner of its own.
const write = async (
  ...statuses: Array<Partial<status.New> & Pick<status.New, "variant">>
): Promise<Written[]> => {
  const written: Written[] = [];
  for (const s of statuses) {
    const owner = s.owner ?? (s.key == null ? await createOwner() : undefined);
    const { key, message } = await client.statuses.set({
      name: "",
      message: uniqueName("message"),
      time: Timestamp.now(),
      ...s,
      owner,
    });
    written.push({ key, message });
  }
  return written;
};

const createAlarm = (): Partial<status.New> & Pick<status.New, "variant"> => ({
  key: uniqueName("alarm"),
  variant: "info",
});

type PlaceCheck = Mock<(params: Notifications.PlaceParams) => Promise<boolean>>;

/**
 * Waits for the count-th place check of the thing with the key, then for the
 * forwarder.
 */
const settleCheck = async (
  check: PlaceCheck,
  key: string,
  count = 1,
): Promise<void> => {
  // Wrapped, since vi.waitFor waits for a promise that its callback returns.
  const { answer } = await vi.waitFor(() => {
    const results = check.mock.calls.flatMap(([params], i) =>
      params.key === key ? [check.mock.results[i]] : [],
    );
    if (results.length < count)
      throw new Error(`the place of ${key} was checked ${results.length} times`);
    const result = results[count - 1];
    if (result.type !== "return") throw new Error(`the place check of ${key} failed`);
    return { answer: result.value };
  });
  await act(async () => {
    await answer;
  });
};

const REPLY: Notifications.Rule = { kind: () => "reply" };
const STATE: Notifications.Rule = { kind: () => "state" };
const DELAYED: Notifications.Rule = { kind: () => "state", warningsDelayed: true };

describe("Notifications.useForward", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("should notify a status that no rule owns at once", async () => {
    await renderForward(client, {});
    const [alarm] = await write(createAlarm());
    expect(await screen.findByText(alarm.message)).toBeTruthy();
  });

  it("should notify a status with an old time", async () => {
    await renderForward(client, {});
    const [alarm] = await write({
      ...createAlarm(),
      time: Timestamp.now().sub(TimeSpan.minutes(1)),
    });
    expect(await screen.findByText(alarm.message)).toBeTruthy();
  });

  describe("reply", () => {
    it("should notify a reply at once, without checking use", async () => {
      const inUse = vi.fn(async () => false);
      await renderForward(client, {
        channel: { ...REPLY, inUse, warningsDelayed: true },
      });
      const [reply] = await write({ variant: "warning" });
      expect(await screen.findByText(reply.message)).toBeTruthy();
      expect(inUse).not.toHaveBeenCalled();
    });

    it("should not notify a reply that reports success", async () => {
      const repliesInPlace = vi.fn(async () => false);
      await renderForward(client, { channel: { ...REPLY, repliesInPlace } });
      const [success] = await write({ variant: "success" });
      await settleWrites(client);
      expect(screen.queryByText(success.message)).toBeNull();
      expect(repliesInPlace).not.toHaveBeenCalled();
    });

    it("should not notify a reply that shows where its command was sent", async () => {
      const shown = await createOwner();
      const repliesInPlace = vi.fn(
        async ({ key }: Notifications.InUseParams) => key === shown.key,
      );
      await renderForward(client, { channel: { ...REPLY, repliesInPlace } });
      const [inPlace, elsewhere] = await write(
        { owner: shown, variant: "error" },
        { variant: "error" },
      );
      await screen.findByText(elsewhere.message);
      expect(screen.queryByText(inPlace.message)).toBeNull();
    });

    it("should not notify a reply after a newer status on its key", async () => {
      const owner = await createOwner();
      let resolve: ((inPlace: boolean) => void) | undefined;
      const repliesInPlace = vi.fn(async ({ key }: Notifications.InUseParams) => {
        if (key !== owner.key) return true;
        return await new Promise<boolean>((r) => (resolve = r));
      });
      await renderForward(client, { channel: { ...REPLY, repliesInPlace } });
      const key = uniqueName("reply");
      const [reply] = await write({ key, owner, variant: "error" });
      await vi.waitFor(() => expect(resolve).toBeDefined());
      await write({ key, owner, variant: "success" });
      await settleWrites(client);
      act(() => resolve?.(false));
      await settleWrites(client);
      expect(screen.queryByText(reply.message)).toBeNull();
    });

    it("should not notify a deleted reply whose check ends late", async () => {
      const owner = await createOwner();
      let resolve: ((inPlace: boolean) => void) | undefined;
      const repliesInPlace = vi.fn(async ({ key }: Notifications.InUseParams) => {
        if (key !== owner.key) return true;
        return await new Promise<boolean>((r) => (resolve = r));
      });
      await renderForward(client, { channel: { ...REPLY, repliesInPlace } });
      const [reply] = await write({ owner, variant: "error" });
      await vi.waitFor(() => expect(resolve).toBeDefined());
      await client.statuses.delete(reply.key);
      await settleWrites(client);
      act(() => resolve?.(false));
      await settleWrites(client);
      expect(screen.queryByText(reply.message)).toBeNull();
    });

    it("should notify a reply whose check fails and print the error", async () => {
      const owner = await createOwner();
      const exc = new Error("The Core is unreachable.");
      const repliesInPlace = vi.fn(async ({ key }: Notifications.InUseParams) => {
        if (key === owner.key) throw exc;
        return true;
      });
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      await renderForward(client, { channel: { ...REPLY, repliesInPlace } });
      const [reply] = await write({ owner, variant: "error" });
      expect(await screen.findByText(reply.message)).toBeTruthy();
      expect(printError).toHaveBeenCalledWith(
        `failed to check where the reply ${reply.key} shows`,
        exc,
      );
      printError.mockRestore();
    });
  });

  describe("state", () => {
    it("should notify a problem only when its thing is in use", async () => {
      const used = await createOwner();
      const inUse = vi.fn(
        async ({ key }: Notifications.InUseParams) => key === used.key,
      );
      await renderForward(client, { channel: { ...STATE, inUse } });
      const [unused, inUseError] = await write(
        { variant: "error" },
        { owner: used, variant: "error" },
      );
      await screen.findByText(inUseError.message);
      expect(screen.queryByText(unused.message)).toBeNull();
    });

    it("should not notify a state that is not a warning or an error", async () => {
      await renderForward(client, { channel: STATE });
      const [info] = await write({ variant: "info" });
      await settleWrites(client);
      expect(screen.queryByText(info.message)).toBeNull();
    });

    it("should check use only when a problem starts on its status", async () => {
      const owner = await createOwner();
      const inUse = vi.fn(async (_: Notifications.InUseParams) => true);
      await renderForward(client, { channel: { ...STATE, inUse } });
      const written = await write(
        { owner, variant: "error" },
        { owner, variant: "error" },
        { owner, variant: "success" },
        { owner, variant: "success" },
        { owner, variant: "error" },
      );
      await screen.findByText(written[4].message);
      // Specs that share the Core write channel statuses too.
      const calls = inUse.mock.calls.filter(([args]) => args.key === owner.key);
      expect(calls).toHaveLength(2);
    });

    it("should drop the pending check of a deleted status", async () => {
      const owner = await createOwner();
      let resolve: ((inUse: boolean) => void) | undefined;
      const inUse = vi.fn(async ({ key: k }: Notifications.InUseParams) => {
        if (k !== owner.key) return false;
        return await new Promise<boolean>((r) => (resolve = r));
      });
      await renderForward(client, { channel: { ...STATE, inUse } });
      const [error] = await write({ owner, variant: "error" });
      await vi.waitFor(() => expect(resolve).toBeDefined());
      await client.statuses.delete(error.key);
      act(() => resolve?.(true));
      await settleWrites(client);
      expect(screen.queryByText(error.message)).toBeNull();
    });

    it("should not notify a deleted status whose check fails", async () => {
      const owner = await createOwner();
      let reject: ((exc: Error) => void) | undefined;
      const inUse = vi.fn(async ({ key: k }: Notifications.InUseParams) => {
        if (k !== owner.key) return false;
        return await new Promise<boolean>((_, r) => (reject = r));
      });
      await renderForward(client, { channel: { ...STATE, inUse } });
      const name = uniqueName("task");
      const [error] = await write({ owner, variant: "error", name });
      await vi.waitFor(() => expect(reject).toBeDefined());
      await client.statuses.delete(error.key);
      act(() => reject?.(new Error("The Core is unreachable.")));
      await settleWrites(client);
      expect(screen.queryByText(name)).toBeNull();
    });

    it("should notify a status whose check fails and print the error", async () => {
      const owner = await createOwner();
      const exc = new Error("The Core is unreachable.");
      const inUse = vi.fn(async ({ key: k }: Notifications.InUseParams) => {
        if (k === owner.key) throw exc;
        return false;
      });
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      await renderForward(client, { channel: { ...STATE, inUse } });
      const name = uniqueName("task");
      const [error] = await write({
        owner,
        variant: "error",
        name,
        message: "Failed to start task",
      });
      expect(await screen.findByText("Failed to start task")).toBeTruthy();
      expect(printError).toHaveBeenCalledWith(
        `failed to check if the thing of ${error.key} is in use`,
        exc,
      );
      printError.mockRestore();
    });
  });

  describe("state in place", () => {
    it("should notify a problem only when no place shows its thing", async () => {
      const shown = await createOwner();
      const statesInPlace: PlaceCheck = vi.fn(async ({ key }) => key === shown.key);
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [inPlace, elsewhere] = await write(
        { owner: shown, variant: "error" },
        { variant: "error" },
      );
      await screen.findByText(elsewhere.message);
      await settleCheck(statesInPlace, shown.key);
      expect(screen.queryByText(inPlace.message)).toBeNull();
    });

    it("should not notify a problem that started in place when it is written again", async () => {
      const owner = await createOwner();
      let shown = true;
      const statesInPlace: PlaceCheck = vi.fn(
        async ({ key }) => key === owner.key && shown,
      );
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [first] = await write({ owner, variant: "error" });
      await settleCheck(statesInPlace, owner.key);
      shown = false;
      const [second] = await write({ owner, variant: "error" });
      await settleWrites(client);
      expect(screen.queryByText(first.message)).toBeNull();
      expect(screen.queryByText(second.message)).toBeNull();
      const [, next] = await write(
        { owner, variant: "success" },
        { owner, variant: "error" },
      );
      expect(await screen.findByText(next.message)).toBeTruthy();
    });

    it("should not notify a later write of a problem while a place shows it", async () => {
      const owner = await createOwner();
      let shown = false;
      const statesInPlace: PlaceCheck = vi.fn(
        async ({ key }) => key === owner.key && shown,
      );
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [first] = await write({ owner, variant: "error" });
      expect(await screen.findByText(first.message)).toBeTruthy();
      shown = true;
      const [second] = await write({ owner, variant: "error" });
      await settleWrites(client);
      await act(async () => {
        await statesInPlace.mock.results.at(-1)?.value;
      });
      shown = false;
      const [third] = await write({ owner, variant: "error" });
      await settleWrites(client);
      expect(statesInPlace).toHaveBeenCalledTimes(2);
      expect(screen.queryByText(second.message)).toBeNull();
      expect(screen.queryByText(third.message)).toBeNull();
    });

    it("should notify a warning in place that turns into an error while no place shows it", async () => {
      const owner = await createOwner();
      let shown = true;
      const statesInPlace: PlaceCheck = vi.fn(
        async ({ key }) => key === owner.key && shown,
      );
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [warning] = await write({ owner, variant: "warning" });
      await settleCheck(statesInPlace, owner.key);
      shown = false;
      const [error] = await write({ owner, variant: "error" });
      expect(await screen.findByText(error.message)).toBeTruthy();
      expect(screen.queryByText(warning.message)).toBeNull();
    });

    it("should drop the answer of a place check that a newer check replaced", async () => {
      const owner = await createOwner();
      const first = Promise.withResolvers<boolean>();
      let checks = 0;
      const statesInPlace: PlaceCheck = vi.fn(async ({ key }) => {
        if (key !== owner.key) return false;
        checks += 1;
        return checks === 1 ? await first.promise : true;
      });
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      await write({ owner, variant: "warning" });
      const [error] = await write({ owner, variant: "error" });
      await settleCheck(statesInPlace, owner.key, 2);
      first.resolve(false);
      await settleCheck(statesInPlace, owner.key);
      expect(screen.queryByText(error.message)).toBeNull();
    });

    it("should notify a later write of a problem while no place shows it", async () => {
      const owner = await createOwner();
      const statesInPlace: PlaceCheck = vi.fn(async () => false);
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [first] = await write({ owner, variant: "error" });
      expect(await screen.findByText(first.message)).toBeTruthy();
      const [second] = await write({ owner, variant: "error" });
      expect(await screen.findByText(second.message)).toBeTruthy();
      expect(statesInPlace).toHaveBeenCalledTimes(2);
    });

    it("should check the place only of a thing in use", async () => {
      const used = await createOwner();
      const unused = await createOwner();
      const inUse = vi.fn(
        async ({ key }: Notifications.InUseParams) => key !== unused.key,
      );
      const statesInPlace: PlaceCheck = vi.fn(async () => false);
      await renderForward(client, { channel: { ...STATE, inUse, statesInPlace } });
      const [, error] = await write(
        { owner: unused, variant: "error" },
        { owner: used, variant: "error" },
      );
      await screen.findByText(error.message);
      const checked = statesInPlace.mock.calls.map(([{ key }]) => key);
      expect(checked).toContain(used.key);
      expect(checked).not.toContain(unused.key);
    });

    it("should not notify a problem in place whose use check fails", async () => {
      const owner = await createOwner();
      const exc = new Error("The Core is unreachable.");
      const inUse = vi.fn(async ({ key }: Notifications.InUseParams) => {
        if (key === owner.key) throw exc;
        return true;
      });
      const statesInPlace: PlaceCheck = vi.fn(async ({ key }) => key === owner.key);
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      await renderForward(client, { channel: { ...STATE, inUse, statesInPlace } });
      const [error] = await write({ owner, variant: "error" });
      await settleCheck(statesInPlace, owner.key);
      expect(screen.queryByText(error.message)).toBeNull();
      expect(printError).toHaveBeenCalledWith(
        `failed to check if the thing of ${error.key} is in use`,
        exc,
      );
      printError.mockRestore();
    });

    it("should notify a problem whose place check fails and print the error", async () => {
      const owner = await createOwner();
      const exc = new Error("The Core is unreachable.");
      const statesInPlace: PlaceCheck = vi.fn(async ({ key }) => {
        if (key === owner.key) throw exc;
        return false;
      });
      const printError = vi.spyOn(console, "error").mockImplementation(() => {});
      await renderForward(client, { channel: { ...STATE, statesInPlace } });
      const [error] = await write({ owner, variant: "error" });
      expect(await screen.findByText(error.message)).toBeTruthy();
      expect(printError).toHaveBeenCalledWith(
        `failed to check where the state ${error.key} shows`,
        exc,
      );
      printError.mockRestore();
    });
  });

  describe("key rules", () => {
    const KEY_RULES: Notifications.KeyRules = { "progress:": STATE };

    it("should not notify a status that matches a state rule by key", async () => {
      await renderForward(client, {}, KEY_RULES);
      const [info] = await write({ key: uniqueName("progress:"), variant: "info" });
      await settleWrites(client);
      expect(screen.queryByText(info.message)).toBeNull();
    });

    it("should notify a problem on a status that matches a rule by key", async () => {
      await renderForward(client, {}, KEY_RULES);
      const [error] = await write({ key: uniqueName("progress:"), variant: "error" });
      expect(await screen.findByText(error.message)).toBeTruthy();
    });
  });

  describe("delayed warnings", () => {
    const fakeTimers = () =>
      vi.useFakeTimers({
        toFake: ["setTimeout", "clearTimeout"],
        shouldAdvanceTime: true,
      });

    it("should notify a warning only when its problem is open after 5 s", async () => {
      fakeTimers();
      await renderForward(client, { channel: DELAYED });
      const [warning] = await write({ variant: "warning" });
      await settleWrites(client);
      expect(screen.queryByText(warning.message)).toBeNull();
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(screen.getByText(warning.message)).toBeTruthy();
    });

    it("should not notify a warning whose problem closes within 5 s", async () => {
      fakeTimers();
      await renderForward(client, { channel: DELAYED });
      const owner = await createOwner();
      const [warning] = await write(
        { owner, variant: "warning" },
        { owner, variant: "success" },
      );
      await settleWrites(client);
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(screen.queryByText(warning.message)).toBeNull();
    });

    it("should notify an error at once", async () => {
      fakeTimers();
      await renderForward(client, { channel: DELAYED });
      const [error] = await write({ variant: "error" });
      await settleWrites(client);
      expect(screen.getByText(error.message)).toBeTruthy();
    });

    it("should not notify a held warning after a newer reply", async () => {
      fakeTimers();
      const rule: Notifications.Rule = {
        kind: (stat) => (status.detailsOf(stat)?.cmd == null ? "state" : "reply"),
        warningsDelayed: true,
      };
      await renderForward(client, { channel: rule });
      const owner = await createOwner();
      const [warning] = await write({ owner, variant: "warning" });
      const { message: reply } = await client.statuses.set({
        owner,
        name: "",
        variant: "error",
        message: uniqueName("reply"),
        time: Timestamp.now(),
        details: { cmd: "start" },
      });
      await screen.findByText(reply);
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(screen.queryByText(warning.message)).toBeNull();
      expect(screen.getByText(reply)).toBeTruthy();
    });

    it("should check the place of a warning only when it is due", async () => {
      fakeTimers();
      const shown = await createOwner();
      const other = await createOwner();
      const statesInPlace: PlaceCheck = vi.fn(async ({ key }) => key === shown.key);
      await renderForward(client, { channel: { ...DELAYED, statesInPlace } });
      const [inPlace, elsewhere] = await write(
        { owner: shown, variant: "warning" },
        { owner: other, variant: "warning" },
      );
      await settleWrites(client);
      const checked = statesInPlace.mock.calls.map(([{ key }]) => key);
      expect(checked).not.toContain(shown.key);
      expect(checked).not.toContain(other.key);
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(await screen.findByText(elsewhere.message)).toBeTruthy();
      await settleCheck(statesInPlace, shown.key);
      expect(screen.queryByText(inPlace.message)).toBeNull();
    });

    it("should not check the place of a thing not in use when its warning is due or worse", async () => {
      fakeTimers();
      const owner = await createOwner();
      const inUse = vi.fn(
        async ({ key }: Notifications.InUseParams) => key !== owner.key,
      );
      const statesInPlace: PlaceCheck = vi.fn(async () => false);
      await renderForward(client, { channel: { ...DELAYED, inUse, statesInPlace } });
      const [warning] = await write({ owner, variant: "warning" });
      await vi.waitFor(() =>
        expect(inUse.mock.calls.map(([{ key }]) => key)).toContain(owner.key),
      );
      await act(async () => {
        await Promise.all(inUse.mock.results.map(({ value }) => value));
      });
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      const [error] = await write({ owner, variant: "error" });
      await settleWrites(client);
      expect(statesInPlace.mock.calls.map(([{ key }]) => key)).not.toContain(owner.key);
      expect(screen.queryByText(warning.message)).toBeNull();
      expect(screen.queryByText(error.message)).toBeNull();
    });

    it("should not notify a warning whose place shows it when it is due", async () => {
      fakeTimers();
      const owner = await createOwner();
      let shown = false;
      const statesInPlace: PlaceCheck = vi.fn(
        async ({ key }) => key === owner.key && shown,
      );
      await renderForward(client, { channel: { ...DELAYED, statesInPlace } });
      const [warning] = await write({ owner, variant: "warning" });
      await settleWrites(client);
      shown = true;
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      await settleCheck(statesInPlace, owner.key);
      expect(screen.queryByText(warning.message)).toBeNull();
    });

    it("should notify a warning that started in place when no place shows it when it is due", async () => {
      fakeTimers();
      const owner = await createOwner();
      let shown = true;
      const statesInPlace: PlaceCheck = vi.fn(
        async ({ key }) => key === owner.key && shown,
      );
      await renderForward(client, { channel: { ...DELAYED, statesInPlace } });
      const [warning] = await write({ owner, variant: "warning" });
      await settleWrites(client);
      shown = false;
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(await screen.findByText(warning.message)).toBeTruthy();
    });

    it.each([
      ["an error", ["error"]],
      ["an error that turns into a warning", ["error", "warning"]],
    ] as const)(
      "should not notify %s that a place showed when no place shows it 5 s later",
      async (_, variants) => {
        fakeTimers();
        const owner = await createOwner();
        let shown = true;
        const statesInPlace: PlaceCheck = vi.fn(
          async ({ key }) => key === owner.key && shown,
        );
        await renderForward(client, { channel: { ...DELAYED, statesInPlace } });
        const written = await write(...variants.map((variant) => ({ owner, variant })));
        await settleWrites(client);
        await settleCheck(statesInPlace, owner.key);
        shown = false;
        act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
        await settleWrites(client);
        const notified = written.filter(({ message }) => screen.queryByText(message));
        expect(notified).toEqual([]);
      },
    );

    it("should not notify a held warning whose status is deleted", async () => {
      fakeTimers();
      await renderForward(client, { channel: DELAYED });
      const [warning] = await write({ variant: "warning" });
      await settleWrites(client);
      await client.statuses.delete(warning.key);
      act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
      expect(screen.queryByText(warning.message)).toBeNull();
    });
  });
});

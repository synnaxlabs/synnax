// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createIdentifier,
  createMaster,
  createReachedStatus,
} from "@/feature/ethercat/testutil";
import { Notifications } from "@/platform/notifications";
import { CaptureStatuses, createConsoleWrapper, installPortalRoot } from "@/testutil";

const client = createTestClient();

/** Creates a master and a model that no other spec uses. */
const createBus = async () => {
  const rack = await client.racks.create({ name: uniqueName("ecat_rack") });
  const master = await createMaster(client, rack.key);
  const model = {
    vendorId: Math.floor(Math.random() * 2 ** 31),
    productCode: Math.floor(Math.random() * 2 ** 31),
  };
  return { master, model };
};

/** Creates a configured slave of the model that is not on the bus. */
const createOld = async (
  master: ethercat.master.Master,
  model: Partial<ethercat.slave.New>,
  name: string = uniqueName("old"),
): Promise<ethercat.slave.Slave> =>
  await client.ethercat.slaves.create({
    rack: master.rack,
    master: master.key,
    name,
    revision: 1,
    identifier: createIdentifier(),
    vendorId: 0,
    productCode: 0,
    ...model,
  });

/** Creates a connected, unconfigured slave of the model on the bus. */
const createNew = async (
  master: ethercat.master.Master,
  model: Partial<ethercat.slave.New>,
): Promise<ethercat.slave.Slave> => {
  const slave = await createBusSlave(client, master, {
    ...model,
    name: uniqueName("new"),
    identifier: "",
    serial: 77,
  });
  await createReachedStatus(client, slave);
  return slave;
};

/** Creates an old slave and a connected new slave of a model no other spec uses. */
const createPair = async () => {
  const { master, model } = await createBus();
  const old = await createOld(master, model);
  const slave = await createNew(master, model);
  return { master, model, old, slave };
};

/** Creates two old slaves, "b" before "a" in time, and a connected new slave. */
const createTwoOld = async () => {
  const { master, model } = await createBus();
  const second = await createOld(master, model, uniqueName("old_b"));
  const first = await createOld(master, model, uniqueName("old_a"));
  const slave = await createNew(master, model);
  return { first, second, slave };
};

const retrieveSlave = async (key: ethercat.slave.Key): Promise<ethercat.slave.Slave> =>
  await client.ethercat.slaves.retrieve({ key });

/** The answers that the prompt about the new slave with name offers, in order. */
const findAnswers = async (name: string): Promise<string[]> =>
  await waitFor(() => {
    const prompt = screen
      .getAllByRole("status")
      .find((el) => within(el).queryByText(name) != null);
    if (prompt == null) throw new Error(`No notification names ${name}`);
    return within(prompt)
      .getAllByRole("button")
      .map((b) => (b.textContent ?? "").trim())
      .filter((t) => t !== "No" && t !== "");
  });

const Listener = (): null => {
  EtherCAT.Device.useListenForReplacements();
  return null;
};

const renderPrompt = async (): Promise<{
  statuses: () => Status.NotificationSpec[];
}> => {
  const { wrapper } = await createConsoleWrapper({ client });
  let latest: Status.NotificationSpec[] = [];
  render(
    <>
      <Listener />
      <Notifications.Feed notifications={EtherCAT.Device.NOTIFICATIONS} />
      <CaptureStatuses onStatuses={(s) => (latest = s)} />
    </>,
    { wrapper },
  );
  return { statuses: () => latest };
};

/** The notification that asks the question, once it shows. */
const findPrompt = async (question: string): Promise<HTMLElement> => {
  await screen.findByText(question);
  const prompt = screen
    .getAllByRole("status")
    .find((el) => within(el).queryByText(question) != null);
  if (prompt == null) throw new Error(`No notification asks "${question}"`);
  return prompt;
};

describe("useListenForReplacements", () => {
  installPortalRoot();

  it("should ask once whether a new slave is the old slave of its model", async () => {
    const { statuses } = await renderPrompt();
    const { master, model, old, slave } = await createPair();
    const question = `Is this your old ${old.name}?`;
    await findPrompt(question);
    await createBusSlave(client, master, model);
    const other = await createPair();
    await findPrompt(`Is this your old ${other.old.name}?`);
    const asked = statuses().filter((s) => s.name === slave.name);
    expect(asked.map((s) => [s.message, s.count])).toEqual([[question, 1]]);
  });

  it("should move the module into the old slave when the user says yes", async () => {
    await renderPrompt();
    const { old, slave } = await createPair();
    const prompt = await findPrompt(`Is this your old ${old.name}?`);
    fireEvent.click(await within(prompt).findByRole("button", { name: "Yes" }));
    await waitFor(async () =>
      expect((await retrieveSlave(old.key)).serial).toEqual(77),
    );
    await waitFor(async () => {
      await expect(retrieveSlave(slave.key)).rejects.toThrow(NotFoundError);
    });
  });

  it("should keep both slaves when the user says no", async () => {
    await renderPrompt();
    const { old, slave } = await createPair();
    const question = `Is this your old ${old.name}?`;
    const prompt = await findPrompt(question);
    fireEvent.click(await within(prompt).findByRole("button", { name: "No" }));
    await waitFor(() => expect(screen.queryByText(question)).toBeNull());
    expect((await retrieveSlave(slave.key)).key).toEqual(slave.key);
    expect((await retrieveSlave(old.key)).serial).toEqual(old.serial);
  });

  it("should name each old slave in order of name when several match", async () => {
    await renderPrompt();
    const { first, second, slave } = await createTwoOld();
    expect(await findAnswers(slave.name)).toEqual([first.name, second.name]);
    fireEvent.click(screen.getByRole("button", { name: second.name }));
    await waitFor(async () =>
      expect((await retrieveSlave(second.key)).serial).toEqual(77),
    );
    expect((await retrieveSlave(first.key)).serial).toEqual(first.serial);
  });

  it("should keep naming the old slave that is left when another is back on the bus", async () => {
    await renderPrompt();
    const { first, second, slave } = await createTwoOld();
    expect(await findAnswers(slave.name)).toHaveLength(2);
    await createReachedStatus(client, first);
    await waitFor(async () =>
      expect(await findAnswers(slave.name)).toEqual([second.name]),
    );
  });

  it("should offer no answer once the old module is back on the bus", async () => {
    await renderPrompt();
    const { old } = await createPair();
    const prompt = await findPrompt(`Is this your old ${old.name}?`);
    await within(prompt).findByRole("button", { name: "Yes" });
    await createReachedStatus(client, old);
    await waitFor(() =>
      expect(within(prompt).queryByRole("button", { name: "Yes" })).toBeNull(),
    );
  });

  it("should offer no answer once the user configures the new slave", async () => {
    await renderPrompt();
    const { old, slave } = await createPair();
    const prompt = await findPrompt(`Is this your old ${old.name}?`);
    await within(prompt).findByRole("button", { name: "Yes" });
    await client.ethercat.slaves.dispatch(
      slave.key,
      ethercat.slave.set({ path: ["identifier"], value: createIdentifier() }),
    );
    await waitFor(() =>
      expect(within(prompt).queryByRole("button", { name: "Yes" })).toBeNull(),
    );
  });
});

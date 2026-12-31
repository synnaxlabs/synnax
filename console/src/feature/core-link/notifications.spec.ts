// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type resource, type status, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { afterEach, describe, expect, it } from "vitest";

import { CoreLink } from "@/feature/core-link";
import { createWaitingLink, deleteMade } from "@/platform/core-link/testutil";
import type { Notifications } from "@/platform/notifications";

const client = createTestClient();

const names: string[] = [];

const createLink = async (
  variant: status.Variant,
  cluster?: string,
): Promise<link.Key> => {
  const name = uniqueName("Central");
  names.push(name);
  const { key } = await createWaitingLink(client, name);
  await client.statuses.set({
    owner: link.resourceID(key),
    name,
    variant,
    message: "Not connected",
    details: { link: key, state: "disconnected", cluster },
    time: TimeStamp.now(),
  });
  return key;
};

const isInPlace = async (
  rule: Notifications.Rule,
  key: string,
  shown: resource.ID[],
): Promise<boolean | undefined> =>
  await rule.statesInPlace?.({
    client,
    key,
    isShown: async (id) => shown.some((s) => s.type === id.type && s.key === id.key),
  });

describe("the notification rules of links", () => {
  const tasks: task.Key[] = [];

  afterEach(async () => {
    await client.tasks.delete(tasks.splice(0));
    await deleteMade(client, names.splice(0));
  });

  it("should leave an outage to the place that shows the link", async () => {
    const key = await createLink("warning");
    const id = link.resourceID(key);
    expect(await isInPlace(CoreLink.NOTIFICATION_RULE, key, [id])).toBe(true);
    expect(await isInPlace(CoreLink.NOTIFICATION_RULE, key, [])).toBe(false);
  });

  it("should notify a problem that a person must repair", async () => {
    const key = await createLink("error");
    const id = link.resourceID(key);
    expect(await isInPlace(CoreLink.NOTIFICATION_RULE, key, [id])).toBe(false);
  });

  it("should leave the ranges of a copy to the place that shows the link", async () => {
    const cluster = uuid.create();
    const id = link.resourceID(await createLink("warning", cluster));
    const prefix = CoreLink.Task.RANGES_PROGRESS_KEY_PREFIX;
    const rule = CoreLink.NOTIFICATION_KEY_RULES[prefix];
    expect(await isInPlace(rule, `${prefix}${cluster}`, [id])).toBe(true);
    expect(await isInPlace(rule, `${prefix}${cluster}`, [])).toBe(false);
    expect(await isInPlace(rule, `${prefix}${uuid.create()}`, [id])).toBe(false);
  });

  describe("withLinkInPlace", () => {
    const RULE = CoreLink.withLinkInPlace({
      kind: () => "state",
      statesInPlace: async ({ key, isShown }) => await isShown(task.resourceID(key)),
    });

    const createBackup = async (key: link.Key): Promise<task.Key> => {
      const made = await client.tasks.create({
        name: uniqueName("Back up"),
        type: link.backup.TASK_TYPE,
        config: { link: key },
      });
      tasks.push(made.key);
      return made.key;
    };

    it("should leave a backup to the place that shows its link", async () => {
      const key = await createLink("warning");
      const backup = await createBackup(key);
      expect(await isInPlace(RULE, backup, [link.resourceID(key)])).toBe(true);
      expect(await isInPlace(RULE, backup, [])).toBe(false);
    });

    it("should notify a backup that fails over a link that is up", async () => {
      const key = await createLink("success");
      const backup = await createBackup(key);
      expect(await isInPlace(RULE, backup, [link.resourceID(key)])).toBe(false);
    });

    it("should keep the place of the task", async () => {
      const backup = await createBackup(await createLink("success"));
      expect(await isInPlace(RULE, backup, [task.resourceID(backup)])).toBe(true);
    });
  });
});

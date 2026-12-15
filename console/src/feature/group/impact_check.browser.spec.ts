// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  group,
  impact,
  NotFoundError,
  resource,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
import { findLastButton, pressEscape } from "@/platform/modals/testutil";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

const client = createTestClient();

const ChannelFolder = Group.createTreeItems([Channel.GROUP_MEMBER]).group;

const createFolder = async (parent?: group.Group): Promise<group.Group> =>
  await client.groups.create({
    ...(parent == null
      ? { scope: "channel" }
      : { parent: group.resourceID(parent.key) }),
    name: uniqueName("folder"),
  });

const folderResource = (g: group.Group) =>
  createResource(group.resourceID(g.key), g.name);

const nodeKey = (g: group.Group) => resource.idToString(group.resourceID(g.key));

/** Opens the menu of folder, open and empty under parent, and presses Delete. */
const pressDelete = async (folder: group.Group, parent: group.Group): Promise<void> => {
  const nodes: PTree.Node<string>[] = [
    { key: nodeKey(parent), children: [{ key: nodeKey(folder), children: [] }] },
  ];
  assertDefined(ChannelFolder.ContextMenu);
  await renderTreeContextMenu(ChannelFolder.ContextMenu, {
    client,
    resources: [folderResource(parent), folderResource(folder)],
    selected: [group.resourceID(folder.key)],
    parentID: group.resourceID(parent.key),
    stateOverrides: { nodes, expanded: [nodeKey(parent), nodeKey(folder)] },
  });
  fireEvent.click(await screen.findByText("Delete"));
};

/**
 * Presses Escape with no act around it, so React renders on its own schedule, as it
 * does for a real key press.
 */
const pressEscapeNow = (): void => {
  const target = document.activeElement ?? document.body;
  target.dispatchEvent(
    new KeyboardEvent("keydown", {
      key: "Escape",
      code: "Escape",
      bubbles: true,
      cancelable: true,
    }),
  );
};

/** Waits for one frame while React may render with no act around it. */
const nextFrame = async (): Promise<void> =>
  await waitFor(async () => {
    await new Promise((resolve) => requestAnimationFrame(resolve));
  });

const expectFolderGone = async (folder: group.Group): Promise<void> =>
  await waitFor(async () => {
    await expect(client.groups.retrieve({ key: folder.key })).rejects.toSatisfy((e) =>
      NotFoundError.matches(e),
    );
  });

const createChannel = async (folder: group.Group): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("ch"),
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });

/**
 * Creates a channel in folder that a table shows, then deletes it, so the Core keeps
 * the deleted channel at its path.
 */
const createDeleted = async (folder: group.Group): Promise<channel.Channel> => {
  const deleted = await createChannel(folder);
  const proj = await client.projects.create({ name: uniqueName("proj") });
  await client.tables.create({
    project: proj.key,
    name: uniqueName("table"),
    columns: [{ key: "a" }],
    rows: [
      {
        key: "r",
        cells: [{ key: "a", config: { variant: "value", channel: deleted.key } }],
      },
    ],
  });
  const change = impact.deleteChannels([deleted.key]);
  const { token } = await client.impact.plan(change);
  await client.impact.apply(change, { token });
  return deleted;
};

/** Waits until the dialog's button named verb takes a click, then returns it. */
const findEnabled = async (verb: string): Promise<HTMLButtonElement> => {
  let button: HTMLButtonElement | null = null;
  await waitFor(() => {
    button = findLastButton(verb);
    expect(button.getAttribute("aria-disabled")).toBeNull();
  });
  assertDefined(button);
  return button;
};

/** Expects that the Core still holds folder. The cache of client can be behind. */
const expectFolderKept = async (folder: group.Group): Promise<void> => {
  const { key } = await createTestClient().groups.retrieve({ key: folder.key });
  expect(key).toBe(folder.key);
};

describe("folder impact dialog cancel checks", () => {
  it("should keep an empty folder delete open on Escape once its apply is sent", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    const apply = client.impact.apply.bind(client.impact);
    let answer = () => {};
    const answered = new Promise<void>((resolve) => {
      answer = resolve;
    });
    let cancelled = false;
    const spy = vi
      .spyOn(client.impact, "apply")
      .mockImplementationOnce(async (...args) => {
        // The apply marks the dialog busy in a later render, and a key press can come
        // first.
        queueMicrotask(() => {
          pressEscapeNow();
          cancelled = true;
        });
        const applied = await apply(...args);
        await answered;
        return applied;
      });
    onTestFinished(() => {
      answer();
      spy.mockRestore();
    });
    await pressDelete(folder, parent);
    await waitFor(() => expect(cancelled).toBe(true));
    await nextFrame();
    expect(document.querySelector("dialog")).not.toBeNull();
    answer();
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    await expectFolderGone(folder);
  });

  it("should keep an empty folder delete open on Escape a frame after its apply starts", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    const apply = client.impact.apply.bind(client.impact);
    let answer = () => {};
    const answered = new Promise<void>((resolve) => {
      answer = resolve;
    });
    let started = false;
    const spy = vi
      .spyOn(client.impact, "apply")
      .mockImplementationOnce(async (...args) => {
        started = true;
        const applied = await apply(...args);
        await answered;
        return applied;
      });
    onTestFinished(() => {
      answer();
      spy.mockRestore();
    });
    await pressDelete(folder, parent);
    await waitFor(() => expect(started).toBe(true));
    await nextFrame();
    await waitFor(async () => {
      pressEscapeNow();
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    expect(document.querySelector("dialog")).not.toBeNull();
    answer();
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    await expectFolderGone(folder);
  });

  it("should apply nothing when an empty plan lands after Escape and before a render", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    const plan = client.impact.plan.bind(client.impact);
    let release = () => {};
    const released = new Promise<void>((resolve) => {
      release = resolve;
    });
    let planned = false;
    const planSpy = vi
      .spyOn(client.impact, "plan")
      .mockImplementationOnce(async (...args) => {
        const result = await plan(...args);
        planned = true;
        await released;
        return result;
      });
    const applySpy = vi.spyOn(client.impact, "apply");
    onTestFinished(() => {
      release();
      planSpy.mockRestore();
      applySpy.mockRestore();
    });
    await pressDelete(folder, parent);
    await waitFor(() => expect(planned).toBe(true));
    await waitFor(async () => {
      pressEscapeNow();
      release();
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    await nextFrame();
    expect(applySpy).not.toHaveBeenCalled();
    await expectFolderKept(folder);
  });
});

describe("folder impact dialog checks after the busy state commits", () => {
  it("should send one apply when Delete is pressed twice in one task", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    await createDeleted(folder);
    await pressDelete(folder, parent);
    const remove = await findEnabled("Delete");
    const applySpy = vi.spyOn(client.impact, "apply");
    onTestFinished(() => applySpy.mockRestore());
    await waitFor(async () => {
      remove.click();
      remove.click();
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    await expectFolderGone(folder);
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    expect(applySpy).toHaveBeenCalledTimes(1);
  });

  it("should show a refused empty folder delete and close on Escape after it", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    // The tree shows the folder empty, but the Core holds a channel in it.
    await createChannel(folder);
    const apply = client.impact.apply.bind(client.impact);
    let release = () => {};
    const released = new Promise<void>((resolve) => {
      release = resolve;
    });
    let started = false;
    const spy = vi
      .spyOn(client.impact, "apply")
      .mockImplementationOnce(async (...args) => {
        started = true;
        await released;
        return await apply(...args);
      });
    onTestFinished(() => {
      release();
      spy.mockRestore();
    });
    await pressDelete(folder, parent);
    await waitFor(() => expect(started).toBe(true));
    await waitFor(async () => {
      pressEscapeNow();
      await new Promise((resolve) => requestAnimationFrame(resolve));
    });
    expect(document.querySelector("dialog")).not.toBeNull();
    release();
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Failed to delete group");
    await pressEscape();
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    await expectFolderKept(folder);
    expect(spy).toHaveBeenCalledTimes(1);
  });

  it("should show the new plan when a deleted channel lands before the auto-apply", async () => {
    const parent = await createFolder();
    const folder = await createFolder(parent);
    const apply = client.impact.apply.bind(client.impact);
    const created: { deleted?: channel.Channel } = {};
    const spy = vi
      .spyOn(client.impact, "apply")
      .mockImplementationOnce(async (...args) => {
        created.deleted = await createDeleted(folder);
        return await apply(...args);
      });
    onTestFinished(() => spy.mockRestore());
    await pressDelete(folder, parent);
    const list = await screen.findByRole("region", { name: "Older deleted channel" });
    assertDefined(created.deleted);
    expect(list.textContent).toContain(
      [parent.name, folder.name, created.deleted.name].join("."),
    );
    await findEnabled("Delete");
    await pressEscape();
    await waitFor(() => expect(document.querySelector("dialog")).toBeNull());
    await expectFolderKept(folder);
    const folderApplies = spy.mock.calls.filter(([c]) => c.type === "delete_groups");
    expect(folderApplies).toHaveLength(1);
  });
});

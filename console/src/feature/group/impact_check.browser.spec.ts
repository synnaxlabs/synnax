// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, NotFoundError, resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/feature/channel";
import { Group } from "@/feature/group";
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
    expect((await client.groups.retrieve({ key: folder.key })).key).toBe(folder.key);
  });
});

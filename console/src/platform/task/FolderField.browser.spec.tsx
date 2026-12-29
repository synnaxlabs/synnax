// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, project } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Flex } from "@synnaxlabs/lyra/flex";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Task } from "@/platform/task";
import { renderInTaskFormWithClient } from "@/platform/task/testutil";
import { formPath } from "@/platform/task/types";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

const formZ = z.looseObject({
  project: project.keyZ.optional(),
  channelGroup: group.keyZ.optional(),
});

const createFolder = async (
  holder?: project.Project,
  name: string = uniqueName("folder"),
): Promise<group.Group> =>
  await client.groups.create({
    name,
    scope: "channel",
    ...(holder != null && { parent: project.resourceID(holder.key) }),
  });

const openFolders = async (values: Record<string, unknown>) => {
  const rendered = await renderInTaskFormWithClient(
    // A task form lays the field out in a line with its other properties.
    <Flex.Box x wrap>
      <Task.FolderField />
    </Flex.Box>,
    { client, values, schema: formZ },
  );
  fireEvent.click(await findDialogTriggerByText("No folder"));
  const search = await screen.findByPlaceholderText("Search folders...");
  const find = async ({ name }: group.Group): Promise<HTMLElement> => {
    fireEvent.change(search, { target: { value: name } });
    // The option that creates a folder with the searched name comes before the answer.
    return await screen.findByRole("option", { name: new RegExp(`^${name}`) });
  };
  return { ...rendered, find };
};

describe("FolderField", () => {
  it("should name the holder of a folder and disable another project's", async () => {
    const [home, other] = [
      await client.projects.create({ name: uniqueName("home") }),
      await client.projects.create({ name: uniqueName("other") }),
    ];
    const [own, shared, foreign] = [
      await createFolder(home),
      await createFolder(),
      await createFolder(other),
    ];
    const { find } = await openFolders({ project: home.key });
    const ownOption = await find(own);
    expect(ownOption.textContent).toBe(own.name);
    expect(ownOption.getAttribute("aria-disabled")).not.toBe("true");
    const sharedOption = await find(shared);
    await waitFor(() => expect(sharedOption.textContent).toContain("Global"));
    expect(sharedOption.getAttribute("aria-disabled")).not.toBe("true");
    const foreignOption = await find(foreign);
    await waitFor(() => expect(foreignOption.textContent).toContain(other.name));
    expect(foreignOption.getAttribute("aria-disabled")).toBe("true");
  });

  it("should set the folder of new channels, and clear it on No folder", async () => {
    const folder = await createFolder();
    const { find, form } = await openFolders({});
    fireEvent.click(await find(folder));
    const chosen = () =>
      form.current?.get(formPath.channelGroup, { optional: true })?.value;
    await waitFor(() => expect(chosen()).toBe(folder.key));
    fireEvent.click(await findDialogTriggerByText(folder.name));
    fireEvent.click(await screen.findByRole("option", { name: "No folder" }));
    await waitFor(() => expect(chosen()).toBeUndefined());
  });

  it("should keep its width with a long folder name", async () => {
    const folder = await createFolder(undefined, uniqueName("folder".repeat(8)));
    const { find } = await openFolders({});
    const widthOf = async (name: string): Promise<number> =>
      (await findDialogTriggerByText(name)).getBoundingClientRect().width;
    const empty = await widthOf("No folder");
    fireEvent.click(await find(folder));
    expect(await widthOf(folder.name)).toBe(empty);
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Project } from "@/feature/project";
import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";
import { Session } from "@/session";

const client = createTestClient();

const createProject = async () =>
  await client.projects.create({ name: uniqueName("project") });

describe("Project.ContextMenu", () => {
  it("should act on the project from its key alone", async () => {
    const proj = await createProject();
    const onRename = vi.fn();
    const { store } = await renderResourceMenu(
      <Project.ContextMenu keys={[proj.key]} onRename={onRename} />,
      { client },
    );
    act(() => {
      store.dispatch(Session.Project.select(proj.key));
    });
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: proj.key }));
    for (const item of [
      "Create line plot",
      "Create log",
      "Create table",
      "Create schematic",
      "Create video",
      "Import components",
      "Copy",
      "Export",
      "Copy link",
      "Copy as JSON",
      "Delete",
    ])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should open the retention rule of the channels in the project", async () => {
    const { key } = await createProject();
    await client.channels.create({
      name: uniqueName("stored"),
      dataType: DataType.FLOAT32,
      project: key,
    });
    await renderResourceMenu(<Project.ContextMenu keys={[key]} />, { client });
    fireEvent.click(await screen.findByText("Retention rule"));
    expect(await screen.findByText("Applies to 1 channel.")).toBeTruthy();
  });

  it("should clear the selected project when it deletes it", async () => {
    const proj = await createProject();
    const { store } = await renderResourceMenu(
      <Project.ContextMenu keys={[proj.key]} />,
      { client },
    );
    act(() => {
      store.dispatch(Session.Project.select(proj.key));
    });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${proj.name}?`);
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.projects.retrieve(proj.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
    await waitFor(() =>
      expect(Session.Project.selectOptionalSelected(store.getState())).toBeUndefined(),
    );
  });
});

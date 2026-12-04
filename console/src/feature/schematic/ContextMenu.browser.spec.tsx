// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Schematic } from "@/feature/schematic";
import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const create = async () => {
  const proj = await client.projects.create({ name: uniqueName("project") });
  return await client.schematics.create({
    project: proj.key,
    name: uniqueName("schematic"),
  });
};

describe("Schematic.ContextMenu", () => {
  it("should act on the schematic from its key alone", async () => {
    const created = await create();
    const onRename = vi.fn();
    await renderResourceMenu(
      <Schematic.ContextMenu keys={[created.key]} onRename={onRename} />,
      { client },
    );
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(
      expect.objectContaining({ key: created.key }),
    );
    for (const item of ["Copy", "Export", "Copy link", "Copy properties", "Delete"])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should delete the schematic from the Core after confirmation", async () => {
    const created = await create();
    await renderResourceMenu(<Schematic.ContextMenu keys={[created.key]} />, {
      client,
    });
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${created.name}?`);
    fireEvent.click(findModalButton("Delete"));
    await waitFor(async () => {
      await expect(client.schematics.retrieve(created.key)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  it("should withhold Rename and Delete from a viewer", async () => {
    const created = await create();
    await renderResourceMenu(
      <Schematic.ContextMenu keys={[created.key]} onRename={() => {}} />,
      { client: await roles.get("Viewer") },
    );
    expect(await screen.findByText("Copy link")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Delete")).toBeNull();
  });
});

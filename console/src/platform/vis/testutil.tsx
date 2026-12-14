// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type Synnax as Client } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import type { record } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { FC } from "react";
import { describe, expect, it, vi } from "vitest";

import { findModalButton, renderResourceMenu } from "@/platform/tree/testutil";
import type { ContextMenuProps } from "@/platform/vis/ContextMenu";

export interface DescribeContextMenuParams<R extends record.KeyedNamed<string>> {
  /** The namespace of the menu, which names the suite, such as "LinePlot". */
  namespace: string;
  /** What a test title calls the visualization, such as "line plot". */
  noun: string;
  ContextMenu: FC<ContextMenuProps<string, R>>;
  /** Creates a visualization in the project. */
  create: (client: Client, project: string) => Promise<R>;
  retrieve: (client: Client, key: string) => Promise<unknown>;
}

/** Tests the menu that `Vis.createContextMenu` creates for a visualization type. */
export const describeContextMenu = <R extends record.KeyedNamed<string>>({
  namespace,
  noun,
  ContextMenu,
  create,
  retrieve,
}: DescribeContextMenuParams<R>): void => {
  const client = createTestClient();
  const roles = new RoleClients(client);
  const createInProject = async () => {
    const proj = await client.projects.create({ name: uniqueName("project") });
    return await create(client, proj.key);
  };

  describe(`${namespace}.ContextMenu`, () => {
    it(`should act on the ${noun} from its key alone`, async () => {
      const created = await createInProject();
      const onRename = vi.fn();
      await renderResourceMenu(
        <ContextMenu keys={[created.key]} onRename={onRename} />,
        { client },
      );
      fireEvent.click(await screen.findByText("Rename"));
      expect(onRename).toHaveBeenCalledWith(
        expect.objectContaining({ key: created.key }),
      );
      for (const item of ["Copy", "Export", "Copy link", "Copy as JSON", "Delete"])
        expect(screen.getByText(item)).toBeTruthy();
    });

    it(`should delete the ${noun} from the Core after confirmation`, async () => {
      const created = await createInProject();
      await renderResourceMenu(<ContextMenu keys={[created.key]} />, { client });
      fireEvent.click(await screen.findByText("Delete"));
      await screen.findByText(`Are you sure you want to delete ${created.name}?`);
      fireEvent.click(findModalButton("Delete"));
      await waitFor(async () => {
        await expect(retrieve(client, created.key)).rejects.toSatisfy((e) =>
          NotFoundError.matches(e),
        );
      });
    });

    it("should withhold Rename and Delete from a viewer", async () => {
      const created = await createInProject();
      await renderResourceMenu(
        <ContextMenu keys={[created.key]} onRename={() => {}} />,
        { client: await roles.get("Viewer") },
      );
      expect(await screen.findByText("Copy link")).toBeTruthy();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Delete")).toBeNull();
    });
  });
};

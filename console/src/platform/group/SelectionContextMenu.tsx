// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import pluralize from "pluralize";

import { ContextMenu } from "@/platform/context-menu";
import { CreateFromSelectionItem } from "@/platform/group/CreateFromSelectionItem";
import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

interface Batch {
  delete: Tree.Delete;
  keys: string[];
  /** The count of the resources, such as "2 line plots". */
  count: string;
}

// Groups the selection by type. Returns null when a type has no delete.
const batchByType = (ids: resource.ID[], items: Tree.Items): Batch[] | null => {
  const batches: Batch[] = [];
  for (const type of new Set(ids.map((id) => id.type))) {
    const item = items[type];
    if (item?.delete == null) return null;
    const keys = ids.filter((id) => id.type === type).map(({ key }) => key);
    const noun = (item.typeName ?? type).toLowerCase();
    batches.push({
      delete: item.delete,
      keys,
      count: pluralize(noun, keys.length, true),
    });
  }
  return batches;
};

/** The menu for a tree selection of more than one resource type. */
export const SelectionContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids, top },
    state,
    client,
    store,
    handleError,
  } = props;
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const hasDeletePermission = Access.useDeleteGranted(ids);
  const resources = Tree.useResources(state, ids);
  const batches = batchByType(ids, Tree.useItems());
  const counts = batches?.map(({ count }) => count).join(", ");
  const confirm = Modals.useConfirmDelete({
    type: "Resource",
    icon: "Delete",
    description: `${counts}. This action cannot be undone.`,
  });
  // The tree lists an NI module on its rack, so only the NI device menu, which reads
  // the chassis of each device, can tell whether a module may sit in a group.
  const groupable = !ids.some(({ type }) => type === "ni_device");
  const handleDelete = (batches: Batch[]) =>
    handleError(async () => {
      if (!(await confirm(resources))) return;
      const results = await Promise.allSettled(
        batches.map(
          async ({ delete: del, keys }) => await del({ client, store, keys }),
        ),
      );
      const failures = batches.flatMap(({ count }, i) => {
        const result = results[i];
        if (result.status === "fulfilled") return [];
        return [{ count, reason: errors.fromUnknown(result.reason) }];
      });
      if (failures.length === 0) return;
      const heading = `Failed to delete ${failures.map(({ count }) => count).join(", ")}`;
      if (failures.length === 1) handleError(failures[0].reason, heading);
      else
        handleError(
          new Error(
            failures
              .map(({ count, reason }) => `${count}: ${reason.message}`)
              .join("\n"),
            { cause: failures.map(({ reason }) => reason) },
          ),
          heading,
        );
    }, "Failed to delete resources");
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && groupable && (
        <>
          <CreateFromSelectionItem {...props} />
          <Impact.MoveToTierItem ids={top} />
          <Menu.Divider />
        </>
      )}
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {hasDeletePermission && batches != null && (
        <>
          <ContextMenu.DeleteItem onClick={() => handleDelete(batches)} />
          <Menu.Divider />
        </>
      )}
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

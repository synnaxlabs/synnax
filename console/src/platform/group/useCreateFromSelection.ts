// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, resource } from "@synnaxlabs/client";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Group } from "@synnaxlabs/pluto";
import { uuid, verbs } from "@synnaxlabs/x";

import { parentFor, placement, retrieveTier } from "@/platform/group/placement";
import { Impact } from "@/platform/impact";
import { Tree } from "@/platform/tree";

interface CreateParams extends Tree.ContextMenuProps {
  group: Pick<group.Group, "key" | "name">;
  /** move moves the selection of the channel tree through the change dialog. */
  move: (params: Impact.MoveParams) => Promise<boolean>;
  /**
   * ancestors are the records above the selection, nearest first, from before the new
   * group takes the selection.
   */
  ancestors: Impact.Named[];
}

const base = Flux.createUpdate<CreateParams>({
  name: Group.RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data }) => {
    const {
      selection: { ancestorID, rootID, top, topAncestors },
      state: { getResource },
      group: { name, key },
      move,
      ancestors,
    } = data;
    const id = group.resourceID(key);
    // Search results show the records of two tiers in one tree, so the tier comes from
    // the first item, or from the top folder above it.
    const tier =
      rootID.type === "channel" && parentFor(ancestorID) == null
        ? await retrieveTier(client, topAncestors[0].at(-2) ?? top[0])
        : undefined;
    const create = client.groups.createRequest({
      key,
      name,
      ...placement(ancestorID, rootID, tier),
    });
    if (rootID.type !== "channel") {
      await client.batch.send([create, ...client.groups.moveRequests(top, id)]);
      return data;
    }
    // A group's name is part of each channel path in it, so the move plans through the
    // Core first. The group exists while the dialog asks, and goes again when nothing
    // moves into it.
    await client.batch.send([create]);
    const moved = await move({
      items: getResource(top),
      into: [{ id, name }, ...ancestors],
    });
    if (!moved) await client.groups.delete(key);
    return data;
  },
});

const beforeUpdate = async ({ data }: Flux.BeforeUpdateParams<CreateParams>) => {
  const key = resource.idToString(group.resourceID(data.group.key));
  const [name, renamed] = await Text.asyncEdit(List.itemNameID(key));
  if (!renamed) return false;
  return { ...data, group: { ...data.group, name } };
};

/**
 * Returns a function that shows a draft group holding the top of the selection, where
 * the selection shows, and creates the group once the user names it.
 */
export const useCreateFromSelection = () => {
  const handleError = Status.useErrorHandler();
  const { updateAsync } = base.useUpdate({ beforeUpdate });
  const move = Impact.useMove();
  return (props: Tree.ContextMenuProps) => {
    const {
      selection: { top },
      state: { addDraft, getAncestors, getParent, setSelection },
    } = props;
    const groupKey = uuid.create();
    const id = group.resourceID(groupKey);
    const key = resource.idToString(id);
    const children = resource.idToString(top);
    // In flat search results the selection shows at the top of the tree, while its real
    // parent is a group.
    const parent = Tree.getCommonParent({ getParent }, children);
    if (parent == null) throw new Error(`${children[0]} does not show in the tree`);
    const ancestorKeys = children.map(
      (child) => new Set(getAncestors(child).map((a) => a.key)),
    );
    const ancestors = getAncestors(children[0]).filter(({ key }) =>
      ancestorKeys.every((keys) => keys.has(key)),
    );
    const done = addDraft({ resource: { key, id, name: "" }, parent, children });
    setSelection([key]);
    handleError(async () => {
      await updateAsync({
        ...props,
        group: { key: groupKey, name: "" },
        move,
        ancestors,
      });
      done();
    }, "Failed to create folder");
  };
};

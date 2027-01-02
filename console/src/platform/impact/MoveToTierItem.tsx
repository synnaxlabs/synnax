// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, group, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Channel, Group, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { type Named, useMoveToTier } from "@/platform/impact/useMove";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";

/** A record that a move between tiers takes, and the tier whose top it sits at. */
interface Movable extends Named {
  tier: Tree.Tier;
}

const keysOf = (ids: resource.ID[], type: resource.Type): string[] =>
  ids.filter((id) => id.type === type).map(({ key }) => key);

const channelToMovable = (ch: channel.Channel): Movable[] =>
  ch.group == null && !ch.builtin
    ? [
        {
          id: channel.resourceID(ch.key),
          name: channel.displayName(ch),
          tier: ch.project ?? null,
        },
      ]
    : [];

const groupToMovable = ({ key, name, scope, parent }: group.Group): Movable[] => {
  if (scope !== "channel" || (parent != null && parent.type !== "project")) return [];
  return [{ id: group.resourceID(key), name, tier: parent?.key ?? null }];
};

export interface MoveToTierItemProps {
  ids: resource.ID[];
}

/**
 * The menu item that moves channels and channel groups out of their projects to Global,
 * or from Global to the open project. It is absent unless each record sits at the top
 * of a project, or each one at the top of Global.
 */
export const MoveToTierItem = ({ ids }: MoveToTierItemProps): ReactElement | null => {
  const channelKeys = keysOf(ids, "channel").map(Number);
  const groupKeys = keysOf(ids, "group");
  const { data: channels = [] } = Channel.useResultMultiple(
    channelKeys.length === 0 ? null : { where: { key: { in: channelKeys } } },
  );
  const { data: groups = [] } = Group.useResultList(
    groupKeys.length === 0 ? null : { key: { in: groupKeys } },
  );
  const open = Session.Project.useSelectOptionalSelected();
  const { data: project } = Project.useResult(open == null ? null : { key: open });
  const granted = Access.useUpdateGranted(ids);
  const move = useMoveToTier();
  const handleError = Status.useErrorHandler();
  const items = [
    ...groups.flatMap(groupToMovable),
    ...channels.flatMap(channelToMovable),
  ];
  if (!granted || ids.length === 0 || items.length !== ids.length) return null;
  const handleMove = (to: Tree.Tier) =>
    handleError(async () => await move(items, to), "Failed to move the records");
  if (items.every(({ tier }) => tier != null))
    return (
      <Menu.Item itemKey="moveToGlobal" onClick={() => handleMove(null)}>
        <Icon.Core />
        Move to Global
      </Menu.Item>
    );
  if (project == null || items.some(({ tier }) => tier != null)) return null;
  return (
    <Menu.Item itemKey="moveToProject" onClick={() => handleMove(project.key)}>
      <Icon.Project />
      Move to {project.name}
    </Menu.Item>
  );
};

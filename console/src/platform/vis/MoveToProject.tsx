// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project } from "@synnaxlabs/client";
import { Avatar } from "@synnaxlabs/lyra/avatar";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

interface ItemProps extends List.ItemRenderProps<project.Key> {
  current?: project.Key;
}

// The project that already holds the records stays in the list, checked and disabled.
const Item = ({ current, ...props }: ItemProps): ReactElement | null => {
  const proj = List.useItem<project.Key, project.Project>(props.itemKey);
  if (proj == null) return null;
  return (
    <Select.Item {...props} gap="small" disabled={props.itemKey === current}>
      <Avatar.Avatar name={proj.name} size="small" />
      <Text.Text overflow="fade">{proj.name}</Text.Text>
    </Select.Item>
  );
};

export interface MoveToProjectProps {
  /** The project that holds every one of the records, if one does. */
  current?: project.Key;
  onMove: (to: project.Key) => void;
}

const Projects = ({ current, onMove }: MoveToProjectProps): ReactElement => {
  const { data, getItem, subscribe, more, search } = Flux.useList(
    (client) => client.projects,
    { name: "projects", pageSize: 20 },
  );
  const handleChange = (next: project.Key | null) => {
    if (next != null) onMove(next);
  };
  return (
    <Menu.Sub itemKey="moveToProject" textValue="Move to project">
      <Menu.SubTrigger>
        <Icon.Project />
        Move to project
      </Menu.SubTrigger>
      <Select.Frame<project.Key, project.Project | undefined>
        value={current}
        onChange={handleChange}
        data={data}
        getItem={getItem}
        subscribe={subscribe}
        onFetchMore={more}
        closeDialogOnSelect
      >
        <Select.Dialog surface="menu" aria-label="Move to project">
          <Select.Body<project.Key> resourceName="project" onSearch={search}>
            {({ key, ...p }) => <Item key={key} {...p} current={current} />}
          </Select.Body>
        </Select.Dialog>
      </Select.Frame>
    </Menu.Sub>
  );
};

/**
 * A submenu that picks another project for the records and passes it to `onMove`. The
 * project that holds them shows checked. Absent while the Core has one project.
 */
export const MoveToProject = (props: MoveToProjectProps): ReactElement | null => {
  // Two projects are enough to tell that there is somewhere to move to.
  const { data } = Flux.useList((client) => client.projects, {
    name: "projects",
    pageSize: 2,
    eager: true,
  });
  return data.length < 2 ? null : <Projects {...props} />;
};

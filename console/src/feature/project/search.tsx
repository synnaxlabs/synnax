// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Project, Synnax } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ContextMenu as ProjectContextMenu } from "@/feature/project/ContextMenu";
import { Handle } from "@/platform/handle";
import { Palette } from "@/platform/palette";
import { Search } from "@/platform/search";
import { Session } from "@/session";

const useOpen = () => {
  const client = Synnax.use();
  const store = Session.useStore();
  const handleError = Status.useErrorHandler();
  return ({ id, name }: resource.Resource) => {
    if (client == null) return;
    handleError(
      async () => {
        const proj = await client.projects.retrieve(id.key);
        store.dispatch(Session.Project.select(proj.key));
      },
      { message: "Failed to select project", name },
    );
  };
};

const ICON = <Icon.Project />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = useOpen();
  const rename = Search.useRenameAction(item, Project.useRename(), "Project", String);
  const enter: Palette.Action = {
    slot: "enter",
    label: "Switch to project",
    onClick: () => open(item),
  };
  return rename == null ? [enter] : [enter, rename];
};

interface ContentKind {
  type: Project.VisualizationType;
  one: string;
  icon: Icon.ReactElement;
}

/** The kinds of work a project holds, in the order the pane lists them. */
const CONTENTS: ContentKind[] = [
  { type: "schematic", one: "schematic", icon: <Icon.Schematic /> },
  { type: "lineplot", one: "line plot", icon: <Icon.LinePlot /> },
  { type: "log", one: "log", icon: <Icon.Log /> },
  { type: "table", one: "table", icon: <Icon.Table /> },
  { type: "video", one: "video", icon: <Icon.Video /> },
];

const Contents = ({ counts }: { counts: Project.Contents }): ReactElement => {
  const held = CONTENTS.filter(({ type }) => counts[type] > 0);
  return (
    <Search.Fields
      fields={[
        {
          value:
            held.length === 0 ? (
              "Empty"
            ) : (
              <Flex.Box y gap={0}>
                {held.map(({ type, one, icon }) => (
                  <Search.Entry key={type} icon={icon}>
                    {strings.count(counts[type], one)}
                  </Search.Entry>
                ))}
              </Flex.Box>
            ),
        },
      ]}
    />
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const selected = Session.Project.useSelectOptionalSelected();
  const counts = Project.useResultContents({ key: item.id.key }).data;
  const handle = Project.useResult({ key: item.id.key }).data?.handle;
  const actions = useActions(item);
  return (
    <>
      <Search.Detail
        icon={ICON}
        title={item.name}
        aside={selected === item.id.key ? "Current project" : "Project"}
      >
        <Handle.Path path={handle} />
        {counts != null && <Contents counts={counts} />}
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <ProjectContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
    />
  );
};

const ListItem = Search.createListItem({
  icon: ICON,
  useOnSelect: useOpen,
  Pane,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { project: ListItem };

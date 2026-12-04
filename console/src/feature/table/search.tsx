// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Table } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";
import { type ReactElement, Suspense } from "react";

import { ContextMenu as TableContextMenu } from "@/feature/table/ContextMenu";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Table />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(item, Table.useRename(), "Table", String);
  return [enter, beside, rename].filter((a) => a != null);
};

const Fields = ({ tableKey }: { tableKey: table.Key }): ReactElement => {
  const { rows, columns, project } = Table.use({ key: tableKey });
  const channels = rows.flatMap(({ cells }) =>
    cells.flatMap(({ config }) => (config.variant === "value" ? [config.channel] : [])),
  );
  return (
    <Search.Fields
      fields={[
        {
          value: (
            <Search.Entry icon={<Icon.Table />}>
              {`${strings.count(rows.length, "row")}, ${strings.count(columns.length, "column")}`}
            </Search.Entry>
          ),
        },
        {
          value: channels.some((c) => c !== 0) ? (
            <Search.ChannelList keys={channels} />
          ) : null,
        },
        {
          value: project != null ? <Search.ProjectName projectKey={project} /> : null,
        },
      ]}
    />
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <>
      <Search.Detail icon={ICON} title={item.name} aside="Table">
        <Suspense fallback={null}>
          <Fields tableKey={item.id.key} />
        </Suspense>
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <TableContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
    />
  );
};

const ListItem = Search.createListItem({ icon: ICON, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { table: ListItem };

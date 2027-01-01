// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Table } from "@synnaxlabs/pluto";
import { primitive, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { readsOf } from "@/feature/table/channels";
import { ContextMenu } from "@/feature/table/ContextMenu";
import { Handle } from "@/platform/handle";
import { Search } from "@/platform/search";

const ICON = <Icon.Table />;

/** The channel that the cell sends commands to. */
const controlsOf = (config: Table.Cell.Config): channel.Key[] =>
  "commandChannel" in config ? [config.commandChannel] : [];

const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const doc = Table.use({ key: resourceKey });
  const { rows, columns, project } = doc;
  const configs = rows.flatMap(({ cells }) => cells.map(({ config }) => config));
  const controls = configs.flatMap(controlsOf).filter(primitive.isNonZero);
  const reads = configs.flatMap(readsOf).filter(primitive.isNonZero);
  return (
    <Search.Fields
      fields={[
        { value: <Handle.GroupedPath record={doc} /> },
        {
          value: (
            <Search.Entry icon={<Icon.Table />}>
              {`${strings.count(rows.length, "row")}, ${strings.count(columns.length, "column")}`}
            </Search.Entry>
          ),
        },
        {
          label: "Controls",
          value: controls.length > 0 ? <Search.ChannelList keys={controls} /> : null,
        },
        {
          label: "Reads",
          value: reads.length > 0 ? <Search.ChannelList keys={reads} /> : null,
        },
        {
          value: project != null ? <Search.ProjectName projectKey={project} /> : null,
        },
      ]}
    />
  );
};

const ListItem = Search.createPanelListItem({
  icon: ICON,
  typeName: "Table",
  useRename: Table.useRename,
  Fields,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { table: ListItem };

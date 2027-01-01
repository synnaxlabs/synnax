// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Schematic } from "@synnaxlabs/pluto";
import { primitive, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/schematic/ContextMenu";
import { Handle } from "@/platform/handle";
import { Search } from "@/platform/search";

const ICON = <Icon.Schematic />;

/** What the schematic drives sets it apart from one that only shows values. */
const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const doc = Schematic.use({ key: resourceKey });
  const { nodes, project } = doc;
  const controls = nodes
    .flatMap(({ config }) => Schematic.Node.commandChannelsOf(config))
    .filter(primitive.isNonZero);
  const reads = nodes.flatMap(({ config }) => Schematic.Node.channelsOf(config));
  return (
    <Search.Fields
      fields={[
        { value: <Handle.GroupedPath record={doc} /> },
        {
          value: (
            <Search.Entry icon={ICON}>
              {strings.count(nodes.length, "symbol")}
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
  typeName: "Schematic",
  useRename: Schematic.useRename,
  Fields,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { schematic: ListItem };

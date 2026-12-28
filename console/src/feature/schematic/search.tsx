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

import { ContextMenu as SchematicContextMenu } from "@/feature/schematic/ContextMenu";
import { Search } from "@/platform/search";

const ICON = <Icon.Schematic />;

/** What the schematic drives sets it apart from one that only shows values. */
const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const { nodes, project } = Schematic.use({ key: resourceKey });
  const controls = nodes
    .flatMap(({ config }) => Schematic.Node.commandChannelsOf(config))
    .filter(primitive.isNonZero);
  const reads = nodes.flatMap(({ config }) => Schematic.Node.channelsOf(config));
  return (
    <Search.ControlFields
      icon={ICON}
      summary={strings.count(nodes.length, "symbol")}
      controls={controls}
      reads={reads}
      project={project}
    />
  );
};

const ListItem = Search.createPanelListItem({
  icon: ICON,
  typeName: "Schematic",
  useRename: Schematic.useRename,
  Fields,
  ContextMenu: SchematicContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { schematic: ListItem };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource, schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Schematic } from "@synnaxlabs/pluto";
import { type ReactElement, Suspense } from "react";

import { ContextMenu as SchematicContextMenu } from "@/feature/schematic/ContextMenu";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.Schematic />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(
    item,
    Schematic.useRename(),
    "Schematic",
    String,
  );
  return [enter, beside, rename].filter((a) => a != null);
};

/** The channel as a list, empty when no channel is set. */
const toList = (key: channel.Key | undefined): channel.Key[] =>
  key == null || key === 0 ? [] : [key];

/** The channels of a symbol node's states that read from channels. */
const sourcesOf = (
  config: schematic.SymbolNodeConfig,
  field: "key" | "command",
): channel.Key[] =>
  config.states.flatMap(({ source }) =>
    source?.type === "channel" ? toList(source[field]) : [],
  );

const controlsOf = (config: schematic.NodeConfig): channel.Key[] => {
  if (config.variant === "symbol")
    return [...sourcesOf(config, "command"), ...config.commands.map((c) => c.channel)];
  return "commandChannel" in config ? toList(config.commandChannel) : [];
};

const readsOf = (config: schematic.NodeConfig): channel.Key[] => {
  if (config.variant === "symbol") return sourcesOf(config, "key");
  if ("stateChannel" in config) return toList(config.stateChannel);
  return "channel" in config && typeof config.channel === "number"
    ? toList(config.channel)
    : [];
};

/** What the schematic drives sets it apart from one that only shows values. */
const Fields = ({ schematicKey }: { schematicKey: schematic.Key }): ReactElement => {
  const { nodes, project } = Schematic.use({ key: schematicKey });
  const controls = nodes.flatMap(({ config }) => controlsOf(config));
  const reads = nodes.flatMap(({ config }) => readsOf(config));
  return (
    <Search.Fields
      fields={[
        {
          value: (
            <Search.Entry icon={ICON}>
              {Search.count(nodes.length, "symbol")}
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

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <>
      <Search.Detail icon={ICON} title={item.name} aside="Schematic">
        <Suspense fallback={null}>
          <Fields schematicKey={item.id.key} />
        </Suspense>
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <SchematicContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
    />
  );
};

const ListItem = Search.createListItem({ icon: ICON, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { schematic: ListItem };

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { core, link, secret } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Link, Synnax } from "@synnaxlabs/pluto";
import { primitive, type record, TimeSpan, type TimeStamp, verbs } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useDeleteModal } from "@/feature/core-link/Delete";
import { Collection } from "@/platform/collection";
import { Connection } from "@/platform/connection";
import { ContextMenu } from "@/platform/context-menu";
import { CoreLink } from "@/platform/core-link";
import { Secret } from "@/platform/secret";
import { Version } from "@/platform/version";
import { Session } from "@/session";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Status", width: "34rem" },
  { name: "Version", width: "16rem" },
];

/** The key of the line of this Core, which has no link to itself. */
const HERE = "here";

type Line = record.KeyedNamed<link.Key> | link.Link;

const isLink = (line: Line): line is link.Link => line.key !== HERE;

const { useUpdate: useRenameHere } = Flux.createUpdate<string>({
  name: "Core",
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    await client.core.rename(data);
    return data;
  },
});

interface VersionCellProps {
  version?: string;
}

const VersionCell = ({ version }: VersionCellProps): ReactElement => (
  <List.Cell>
    <Text.Text color={9}>
      {version == null ? "Unknown" : Version.format(version)}
    </Text.Text>
  </List.Cell>
);

const HereItem = (props: List.ItemProps<link.Key>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<link.Key, Line>(itemKey);
  const itemClass = Collection.useItemClass(itemKey);
  const status = Synnax.useConnectionStatus();
  const canRename = Access.useUpdateGranted(core.RESOURCE_ID);
  const { update: rename } = useRenameHere();
  if (item == null) return null;
  return (
    <Select.Item<link.Key>
      {...props}
      checkable
      align="center"
      aria-label={item.name}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Flex.Box x align="center" gap="medium">
            <Text.MaybeEditable
              id={List.itemNameID(itemKey)}
              value={item.name}
              onChange={canRename && ((name) => rename(name))}
              allowDoubleClick={false}
              overflow="fade"
            />
            <Badge.Badge>This Core</Badge.Badge>
          </Flex.Box>
        </List.Cell>
        <List.Cell>
          <Flex.Box x align="center">
            <Badge.Badge status={status.variant}>
              {Connection.label(status)}
            </Badge.Badge>
          </Flex.Box>
        </List.Cell>
        <VersionCell version={status.details.nodeVersion} />
      </List.Cells>
    </Select.Item>
  );
};

/** Names a time in the past: "14:05", "yesterday 14:05", or "Dec 24 14:05". */
const formatSince = (since: TimeStamp, now: TimeStamp): string => {
  const time = Telem.Text.formatTime(since, TimeSpan.MINUTE);
  const day = Telem.Text.describeDay(since, now);
  if (day === "Today") return time;
  return `${day === "Yesterday" ? "yesterday" : day} ${time}`;
};

/** Whether the link is down, and not only on its first try. */
const isDown = ({ details: { state } }: link.Status): boolean =>
  state === "disconnected" || state === "shut_down";

const nextMinute = (now: TimeStamp): TimeStamp => now.add(TimeSpan.MINUTE);

const LinkItem = (props: List.ItemProps<link.Key>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<link.Key, link.Link>(itemKey);
  const itemClass = Collection.useItemClass(itemKey);
  const canRename = Access.useUpdateGranted(link.resourceID(itemKey));
  const { update: rename } = Link.useRename();
  const now = useNow(nextMinute);
  const unknown = Synnax.useUnknownStatus(item?.status);
  if (item == null) return null;
  const { name, status } = item;
  return (
    <Select.Item<link.Key>
      {...props}
      checkable
      align="center"
      aria-label={name}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            value={name}
            onChange={canRename && ((name) => rename({ key: itemKey, name }))}
            allowDoubleClick={false}
            overflow="fade"
          />
        </List.Cell>
        <List.Cell>
          <Flex.Box x align="center" gap="medium">
            <CoreLink.StatusBadge status={status} />
            {status != null && unknown == null && isDown(status) && (
              <Text.Text level="small" color={9} overflow="fade">
                since {formatSince(status.time, now)}
              </Text.Text>
            )}
          </Flex.Box>
        </List.Cell>
        <VersionCell version={status?.details.version} />
      </List.Cells>
    </Select.Item>
  );
};

const CoresMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  const { getItem } = List.useUtilContext<link.Key, Line>();
  const single = keys.length === 1 ? getItem?.(keys[0]) : undefined;
  const target = single != null && isLink(single) ? single : undefined;
  const route = target?.route;
  const canRename = Access.useUpdateGranted(
    single?.key === HERE ? core.RESOURCE_ID : link.resourceID(keys),
  );
  const canReplaceKey = Access.useUpdateGranted(
    target == null ? [] : secret.resourceID(target.secret),
  );
  const canDelete = Access.useDeleteGranted(link.resourceID(keys));
  const openEdit = CoreLink.useEditModal();
  const openReplace = Secret.useCreateModal();
  const openDelete = useDeleteModal();
  return (
    <ContextMenu.Menu>
      {single != null && canRename && (
        <ContextMenu.RenameItem
          onClick={() => Text.edit(List.itemNameID(single.key))}
        />
      )}
      {target != null && route?.type === "dial" && canRename && (
        <Menu.Item
          itemKey="editConnection"
          onClick={() => openEdit({ link: target, route })}
        >
          <Icon.Edit />
          Edit connection
        </Menu.Item>
      )}
      {target != null && canReplaceKey && (
        <Menu.Item
          itemKey="replaceKey"
          onClick={() => void openReplace({ replace: target.secret })}
        >
          <Icon.Refresh />
          Replace API key
        </Menu.Item>
      )}
      <Menu.Divider />
      {target != null && canDelete && (
        <ContextMenu.DeleteItem onClick={() => openDelete({ link: target })} />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const menu = Component.renderProp(CoresMenu);

/** Lists this Core first, unless the links cannot be read, so that the error shows. */
const useLines = (): Collection.TableData<link.Key, Line> => {
  const { coreName } = Synnax.useConnectionStatus().details;
  const selected = Session.Core.useSelectSelected();
  const name = primitive.isNonZero(coreName) ? coreName : (selected?.name ?? "Core");
  const links = Link.useList({ pageSize: 100 });
  const here = List.useStaticData<link.Key, Line>({
    data: links.variant === "error" ? [] : [{ key: HERE, name }],
  });
  return {
    ...links,
    ...List.useCombinedData<link.Key, Line>({ first: here, second: links }),
    search: (term) => {
      here.search(term);
      links.search(term);
    },
  };
};

const CoresTable = (): ReactElement => {
  const list = useLines();
  const canConnect = Access.useCreateGranted(link.TYPE_RESOURCE_ID);
  const openConnect = CoreLink.useConnectModal();
  return (
    <Flex.Box y gap="medium">
      <Text.Text level="h5">Cores</Text.Text>
      <Collection.Table<link.Key, Line>
        list={list}
        columns={COLUMNS}
        noun="Cores"
        menu={menu}
        createLabel={canConnect ? "Connect a Core" : undefined}
        onCreate={() => void openConnect()}
      >
        {({ key, ...p }) =>
          p.itemKey === HERE ? (
            <HereItem key={key} {...p} />
          ) : (
            <LinkItem key={key} {...p} />
          )
        }
      </Collection.Table>
    </Flex.Box>
  );
};

/**
 * This Core and every Core that it has a link to, with whether each link is up. The
 * menu of a line renames it, edits its connection, or deletes the link. It shows
 * nothing to a person who may not see links.
 */
export const Cores = (): ReactElement | null =>
  Access.useRetrieveGranted(link.TYPE_RESOURCE_ID) ? <CoresTable /> : null;

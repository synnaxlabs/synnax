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
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Link, Synnax } from "@synnaxlabs/pluto";
import { primitive, type record, verbs } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useState } from "react";

import { useDeleteModal } from "@/feature/core-link/Delete";
import { Backups, Details, LinkProblem } from "@/feature/core-link/Details";
import type { Problem } from "@/feature/core-link/problems";
import { HereReader, LinkReader, type Reading } from "@/feature/core-link/Reader";
import { formatSince, nextMinute } from "@/feature/core-link/since";
import { Collection } from "@/platform/collection";
import { Connection } from "@/platform/connection";
import { ContextMenu } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { CoreLink } from "@/platform/core-link";
import { Secret } from "@/platform/secret";
import { Version } from "@/platform/version";
import { Session } from "@/session";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Status", width: "50rem" },
  { name: "Version", width: "18rem" },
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

type Readings = Partial<Record<link.Key, Reading>>;

interface CellsProps extends Pick<Reading, "problems"> {
  /** Shows while the Core tells of no problem. */
  status: ReactNode;
  /** The version to show. A linked Core shows its own only when it differs. */
  version?: string;
}

interface ProblemsProps {
  problems: Problem[];
}

const Problems = ({ problems: [worst, ...rest] }: ProblemsProps): ReactElement => {
  const { name, message, since, variant, kind } = worst;
  const now = useNow(nextMinute);
  const what = kind === "task" ? `${name}: ${message}` : message;
  const others = rest.length === 0 ? "" : `, and ${rest.length} more`;
  return (
    <Flex.Box x align="center" gap="small">
      <Text.Text status={variant} overflow="fade">
        {what}
      </Text.Text>
      <Text.Text level="small" color={9} overflow="nowrap">
        since {formatSince(since, now)}
        {others}
      </Text.Text>
    </Flex.Box>
  );
};

/** The cells of a Core after its name. */
const Cells = ({ problems, status, version }: CellsProps): ReactElement => (
  <>
    <List.Cell>
      {problems != null && problems.length > 0 ? (
        <Problems problems={problems} />
      ) : (
        status
      )}
    </List.Cell>
    <List.Cell>
      {version != null && <Text.Text color={9}>{Version.format(version)}</Text.Text>}
    </List.Cell>
  </>
);

interface ItemProps
  extends
    List.ItemProps<link.Key>,
    Pick<Collection.ExpandableItemProps, "open" | "onOpenChange"> {
  reading?: Reading;
  /** The service of a Core, which reads from the Core around it. */
  service: ReactNode;
}

const HereItem = ({ reading, service, ...props }: ItemProps): ReactElement | null => {
  const item = List.useItem<link.Key, Line>(props.itemKey);
  const status = Synnax.useConnectionStatus();
  const canRename = Access.useUpdateGranted(core.RESOURCE_ID);
  const { update: rename } = useRenameHere();
  if (item == null) return null;
  const problems = reading?.problems ?? null;
  return (
    <Collection.ExpandableItem
      {...props}
      name={item.name}
      onRename={canRename && ((name) => rename(name))}
      badges={<Badge.Badge>This Core</Badge.Badge>}
      detailsProps={{ "aria-label": `${item.name} details` }}
      details={
        problems == null ? (
          <Text.Text color={9}>{Connection.label(status)}</Text.Text>
        ) : (
          <Details problems={problems}>{service}</Details>
        )
      }
    >
      <Cells
        problems={problems}
        status={
          <Flex.Box x>
            <Badge.Badge status={status.variant}>
              {Connection.label(status)}
            </Badge.Badge>
          </Flex.Box>
        }
        version={status.details.nodeVersion}
      />
    </Collection.ExpandableItem>
  );
};

/** Whether the link is down, and not only on its first try. */
const isDown = ({ details: { state } }: link.Status): boolean =>
  state === "disconnected" || state === "shut_down";

const LinkItem = ({ reading, service, ...props }: ItemProps): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<link.Key, link.Link>(itemKey);
  const canRename = Access.useUpdateGranted(link.resourceID(itemKey));
  const { update: rename } = Link.useRename();
  const now = useNow(nextMinute);
  const unknown = Synnax.useUnknownStatus(item?.status);
  const { nodeVersion } = Synnax.useConnectionStatus().details;
  if (item == null) return null;
  const { name, status } = item;
  const { client = null, problems = null, error = null } = reading ?? {};
  const silent = error != null && status?.details.state === "connected";
  let badge = <CoreLink.StatusBadge status={status} />;
  if (silent && unknown == null)
    badge = <Badge.Badge status="warning">No answer</Badge.Badge>;
  // Until the Core answers, "Connected" would look like good news.
  else if (unknown == null && problems == null && status?.details.state === "connected")
    badge = <Badge.Badge>Reading</Badge.Badge>;
  let details: ReactElement;
  if (client != null && problems != null)
    details = (
      <Core.ScopeProvider scope={{ client, name }}>
        <Details problems={problems}>{service}</Details>
      </Core.ScopeProvider>
    );
  else if (silent)
    details = (
      <LinkProblem variant="warning" message="No answer" description={error.message} />
    );
  else if (status == null || status.details.state === "connected")
    details = <Text.Text color={9}>Reading {name}</Text.Text>;
  else
    details = (
      <LinkProblem
        variant={status.variant}
        message={status.message}
        description={status.description}
        time={status.time}
      />
    );
  return (
    <Collection.ExpandableItem
      {...props}
      name={name}
      onRename={canRename && ((name) => rename({ key: itemKey, name }))}
      detailsProps={{ "aria-label": `${name} details` }}
      details={
        <Flex.Box y gap="huge">
          {details}
          <Backups linkKey={itemKey} />
        </Flex.Box>
      }
    >
      <Cells
        problems={problems}
        status={
          <Flex.Box x align="center" gap="medium">
            {badge}
            {status != null && unknown == null && isDown(status) && (
              <Text.Text level="small" color={9} overflow="fade">
                since {formatSince(status.time, now)}
              </Text.Text>
            )}
          </Flex.Box>
        }
        version={
          status?.details.version === nodeVersion ? undefined : status?.details.version
        }
      />
    </Collection.ExpandableItem>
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

/** How much a Core needs a person: the lower, the more. */
const rank = ({ problems, error, state }: Reading): number => {
  if (problems?.some(({ variant }) => variant === "error")) return 0;
  if (state === "disconnected" || error != null) return 1;
  if (problems != null && problems.length > 0) return 1;
  return state === "shut_down" ? 3 : 2;
};

export interface CoresProps {
  /** Shows the service that runs the Core around it. */
  service: ReactNode;
}

const CoresTable = ({ service }: CoresProps): ReactElement => {
  const list = useLines();
  const canCreate = Access.useCreateGranted(link.TYPE_RESOURCE_ID);
  const openCreate = CoreLink.useCreateModal();
  const [opened, setOpened] = useState<link.Key | null>(null);
  const [readings, setReadings] = useState<Readings>({});
  const read = (key: link.Key, reading: Reading | null): void =>
    setReadings((prev) => ({ ...prev, [key]: reading ?? undefined }));
  const rankOf = (key: link.Key): number => {
    if (key === HERE) return -1;
    const reading = readings[key];
    return reading == null ? 2 : rank(reading);
  };
  return (
    <Flex.Box y gap="medium">
      <Text.Text level="h5">Cores</Text.Text>
      {list.data.map((key) =>
        key === HERE ? (
          <HereReader key={key} onChange={(r) => read(key, r)} />
        ) : (
          <LinkReader key={key} linkKey={key} onChange={(r) => read(key, r)} />
        ),
      )}
      <Collection.Table<link.Key, Line>
        list={{ ...list, data: list.data.toSorted((a, b) => rankOf(a) - rankOf(b)) }}
        columns={COLUMNS}
        noun="Cores"
        menu={menu}
        createLabel={canCreate ? "Link a Core" : undefined}
        onCreate={() => void openCreate()}
      >
        {({ key, ...p }) => {
          const { itemKey } = p;
          const props = {
            ...p,
            service,
            reading: readings[itemKey],
            open: opened === itemKey,
            onOpenChange: (open: boolean) => setOpened(open ? itemKey : null),
          };
          return itemKey === HERE ? (
            <HereItem key={key} {...props} />
          ) : (
            <LinkItem key={key} {...props} />
          );
        }}
      </Collection.Table>
    </Flex.Box>
  );
};

/**
 * This Core and every Core that it has a link to, with the worst problem of each, and
 * its version where it differs. The Core that needs a person most comes
 * first. A click shows what one Core holds and the service that runs it. The menu of a
 * line renames it, edits its connection, or deletes the link. It shows nothing to a
 * person who may not see links.
 */
export const Cores = (props: CoresProps): ReactElement | null =>
  Access.useRetrieveGranted(link.TYPE_RESOURCE_ID) ? <CoresTable {...props} /> : null;

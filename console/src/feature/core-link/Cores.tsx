// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core-link/Cores.css";

import { core, installation, link, secret } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Flux, Link, Synnax } from "@synnaxlabs/pluto";
import { primitive, type record, semver, type TimeStamp, verbs } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useState } from "react";

import { useDeleteModal } from "@/feature/core-link/Delete";
import { Backups, Details, LinkProblem } from "@/feature/core-link/Details";
import { keepOrder, type Readings, sortByNeed } from "@/feature/core-link/order";
import type { Problem } from "@/feature/core-link/problems";
import { HereReader, LinkReader, type Reading } from "@/feature/core-link/Reader";
import { formatSince, nextMinute } from "@/feature/core-link/since";
import { useUpdateModal } from "@/feature/core-link/UpdateCores";
import { Collection } from "@/platform/collection";
import { Connection } from "@/platform/connection";
import { ContextMenu } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { CoreLink } from "@/platform/core-link";
import { CSS } from "@/platform/css";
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

/** What the list says of a Core. */
interface State extends Pick<Problem, "message"> {
  variant: Status.Variant;
  /** Why, for the tooltip. */
  description?: string;
  since?: TimeStamp;
  /** How many more problems the Core has. */
  more?: number;
}

const stateOf = ([worst, ...rest]: Problem[]): State => {
  const { name, message, description, since, variant, kind } = worst;
  return {
    variant,
    message: kind === "task" ? `${name}: ${message}` : message,
    description,
    since,
    more: rest.length,
  };
};

const StateText = (state: State): ReactElement => {
  const { variant, message, description, since, more = 0 } = state;
  const now = useNow(nextMinute);
  const text = <Status.Summary variant={variant} message={message} overflow="fade" />;
  return (
    <Flex.Box x align="center" gap="small" className={CSS.B("core-state")}>
      {primitive.isNonZero(description) ? (
        <Tooltip.Dialog location="bottom">
          <Status.Summary
            variant={variant}
            message={message}
            description={description}
            hideIcon
            level="small"
          />
          {text}
        </Tooltip.Dialog>
      ) : (
        text
      )}
      {since != null && (
        <Text.Text level="small" color={9} overflow="nowrap">
          since {formatSince(since, now)}
          {more > 0 && `, and ${more} more`}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

interface CellsProps {
  state: State;
  /** The last version that this Core knows. */
  version?: string;
}

/** The cells of a Core after its name. */
const Cells = ({ state, version }: CellsProps): ReactElement => (
  <>
    <List.Cell>
      <StateText {...state} />
    </List.Cell>
    <List.Cell>
      <Text.Text color={9}>
        {version == null ? "Unknown" : Version.format(version)}
      </Text.Text>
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
        state={
          problems != null && problems.length > 0
            ? stateOf(problems)
            : { variant: status.variant, message: Connection.label(status) }
        }
        version={status.details.nodeVersion}
      />
    </Collection.ExpandableItem>
  );
};

/** Whether the link is down, and not only on its first try. */
const isDown = ({ details: { state } }: link.Status): boolean =>
  state === "disconnected" || state === "shut_down";

const UNKNOWN: State = { variant: "disabled", message: "Unknown" };

/** What the list says of a linked Core while this Core is in reach. */
const linkedStateOf = (
  status: link.Status | undefined,
  { problems, error }: Pick<Reading, "problems" | "error">,
): State => {
  if (status == null) return UNKNOWN;
  const { variant, message, description, time } = status;
  if (status.details.state === "connected") {
    if (error != null)
      return { variant: "warning", message: "No answer", description: error.message };
    // Until the Core answers, "Connected" would look like good news.
    if (problems == null) return { variant: "loading", message: "Reading" };
    if (problems.length > 0) return stateOf(problems);
  }
  return {
    variant,
    message,
    description,
    since: isDown(status) ? time : undefined,
  };
};

interface UpdateButtonProps {
  /** The versions of the linked Cores. */
  versions: string[];
  /** Whether a Driver of any Core can update to the release of its Core. */
  hasOldDrivers?: boolean;
}

interface UpdateFromProps extends UpdateButtonProps {
  /** The version of this Core. */
  current: string;
}

const UpdateFrom = ({
  current,
  versions,
  hasOldDrivers = false,
}: UpdateFromProps): ReactElement | null => {
  const { version: newer, pending } = Version.useNewerCore(current);
  const version = newer ?? current;
  const canUpdate = Access.useUpdateGranted(installation.RESOURCE_ID);
  const open = useUpdateModal();
  const isOld =
    hasOldDrivers || [current, ...versions].some((v) => semver.older(v, version));
  // Before the answer, an update could open for a release that is not the newest.
  if (pending || !isOld || !canUpdate) return null;
  return (
    <Button.Button variant="outlined" onClick={() => open({ version })}>
      <Icon.Download />
      Update Cores
    </Button.Button>
  );
};

/** Opens the update of every Core. Shows nothing while no Core or Driver needs one. */
const UpdateButton = (props: UpdateButtonProps): ReactElement | null => {
  const { nodeVersion } = Synnax.useConnectionStatus().details;
  if (primitive.isZero(nodeVersion)) return null;
  return <UpdateFrom {...props} current={nodeVersion} />;
};

const LinkItem = ({ reading, service, ...props }: ItemProps): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<link.Key, link.Link>(itemKey);
  const canRename = Access.useUpdateGranted(link.resourceID(itemKey));
  const { update: rename } = Link.useRename();
  const unknown = Synnax.useUnknownStatus(item?.status);
  if (item == null) return null;
  const { name, status } = item;
  const { client = null, problems = null, error = null } = reading ?? {};
  const silent = error != null && status?.details.state === "connected";
  const state =
    unknown == null
      ? linkedStateOf(status, { problems, error })
      : { ...UNKNOWN, description: unknown.description };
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
        // The time of any other status starts again at each connect.
        time={isDown(status) ? status.time : undefined}
        action={
          status.details.state === "other_release" &&
          status.details.version != null && (
            <UpdateButton versions={[status.details.version]} />
          )
        }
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
      <Cells state={state} version={status?.details.version} />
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
  // A line that moves under the pointer makes a person click another Core.
  const [isPointed, setIsPointed] = useState(false);
  const [held, setHeld] = useState<link.Key[] | null>(null);
  const read = (key: link.Key, reading: Reading | null): void =>
    setReadings((prev) => ({ ...prev, [key]: reading ?? undefined }));
  const isOpen = opened != null && list.data.includes(opened);
  const versions = Object.values(readings)
    .map((reading) => reading?.status?.details.version)
    .filter((version) => version != null);
  const sorted = sortByNeed(list.data, HERE, readings);
  const shown =
    held != null && (isOpen || isPointed) ? keepOrder(held, sorted) : sorted;
  return (
    <Flex.Box
      y
      gap="medium"
      onPointerEnter={() => {
        setHeld(shown);
        setIsPointed(true);
      }}
      onPointerLeave={() => setIsPointed(false)}
    >
      <Flex.Box x align="center" justify="between">
        <Text.Text level="h5">Cores</Text.Text>
        <UpdateButton
          versions={versions}
          hasOldDrivers={Object.values(readings).some((r) => r?.hasOldDrivers)}
        />
      </Flex.Box>
      {list.data.map((key) =>
        key === HERE ? (
          <HereReader key={key} onChange={(r) => read(key, r)} />
        ) : (
          <LinkReader key={key} linkKey={key} onChange={(r) => read(key, r)} />
        ),
      )}
      <Collection.Table<link.Key, Line>
        list={{ ...list, data: shown }}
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
            onOpenChange: (open: boolean) => {
              setHeld(shown);
              setOpened(open ? itemKey : null);
            },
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
 * This Core and every Core that it has a link to, with the worst problem and the
 * version of each. The Cores that need a person come first, but no line moves while the
 * pointer is on the list or the details of a Core are open. A click shows what one Core
 * holds and the service that runs it. The menu of a line renames it, edits its
 * connection, or deletes the link. It shows nothing to a person who may not see links.
 */
export const Cores = (props: CoresProps): ReactElement | null =>
  Access.useRetrieveGranted(link.TYPE_RESOURCE_ID) ? <CoresTable {...props} /> : null;

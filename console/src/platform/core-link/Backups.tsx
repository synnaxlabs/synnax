// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, link } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Synnax } from "@synnaxlabs/pluto";
import { type record, TimeStamp, verbs } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef } from "react";

import { Code } from "@/platform/code";
import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { Modals } from "@/platform/modals";
import { Runtime } from "@/platform/runtime";
import { Version } from "@/platform/version";

const RESOURCE_NAME = "backup";

const {
  useResult,
  useRefresh: useRefreshAll,
  useInvalidate: useInvalidateAll,
} = Flux.createRetrieve<Record<never, never>, link.backup.Backup[]>({
  name: RESOURCE_NAME,
  retrieve: async ({ client }) =>
    (await client.links.backups.retrieve()).sort((a, b) =>
      Number(b.time.valueOf() - a.time.valueOf()),
    ),
});

const ALL = {};

/** The label of the button that opens the list of `count` backups. */
export const showBackupsLabel = (count: number): string =>
  count === 1 ? "Show" : `Show all ${count}`;

/**
 * Reads the backups of every linked Core that this Core keeps, the newest first. No
 * signal tells of a backup, so each mount reads again.
 * @param last - When the newest backup was made. A new time reads them again.
 */
export const useBackups = (
  last?: TimeStamp,
): Pick<ReturnType<typeof useResult>, "data" | "variant" | "status"> => {
  const { data, variant, status } = useResult(ALL);
  const refresh = useRefreshAll();
  const invalidate = useInvalidateAll();
  const time = last?.valueOf();
  const seen = useRef(time);
  useEffect(() => {
    if (seen.current === time) return;
    seen.current = time;
    refresh(ALL);
  }, [time]);
  useEffect(() => () => invalidate(ALL), []);
  return { data, variant, status };
};

const { useUpdate: useDelete } = Flux.createUpdate<link.backup.Key[]>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.links.backups.delete(data);
    return data;
  },
});

type Line = record.KeyedNamed<string> & { backup: link.backup.Backup };

const lineOf = (backup: link.backup.Backup): Line => ({
  key: `${backup.core}/${backup.time.valueOf()}`,
  name: backup.name,
  backup,
});

const timeOf = ({ time }: link.backup.Backup): string =>
  new TimeStamp(time).toString("dateTime", "local");

const COLUMNS: List.Column[] = [
  { name: "Core", width: "minmax(20rem, 1fr)" },
  { name: "Time", width: "34rem" },
  { name: "Release", width: "16rem" },
  { name: "Size", width: "14rem" },
  Collection.MENU_COLUMN,
];

const BackupItem = (props: List.ItemProps<string>): ReactElement | null => {
  const item = List.useItem<string, Line>(props.itemKey);
  const itemClass = Collection.useItemClass(props.itemKey);
  if (item == null) return null;
  const { name, backup } = item;
  const label = `${name}, ${timeOf(backup)}`;
  return (
    <Select.Item<string>
      {...props}
      checkable
      align="center"
      aria-label={label}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Text.Text overflow="fade">{name}</Text.Text>
        </List.Cell>
        <List.Cell>
          <Text.Text color={9} variant="numeric" overflow="fade">
            {timeOf(backup)}
          </Text.Text>
        </List.Cell>
        <List.Cell>
          <Text.Text color={9}>{Version.format(backup.version)}</Text.Text>
        </List.Cell>
        <List.Cell>
          <Text.Text color={9} variant="numeric">
            {backup.size.toString("semantic")}
          </Text.Text>
        </List.Cell>
        <List.Cell>
          <Collection.MenuButton name={label} />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

const BackupsMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  const client = Synnax.use();
  const { getItem } = List.useUtilContext<string, Line>();
  const lines = getItem?.(keys) ?? [];
  const canSave = Access.useCreateGranted(link.backup.RESOURCE_ID);
  const canDelete = Access.useDeleteGranted(link.backup.RESOURCE_ID);
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  const refresh = useRefreshAll();
  const { update: remove } = useDelete({ afterSuccess: () => refresh(ALL) });
  const confirm = Modals.useConfirmDelete({
    type: "Backup",
    icon: <Icon.Core />,
    description: "This action cannot be undone.",
  });
  const handleSave = ({ name, backup }: Line): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await download({
        open: async () => await client.links.backups.download(backup),
        name: `${name} ${new TimeStamp(backup.time).toString("ISODate", "local")}`,
        extension: "tar",
      });
    }, "Failed to save the backup");
  return (
    <ContextMenu.Menu>
      {lines.length === 1 && canSave && (
        <Menu.Item itemKey="save" onClick={() => handleSave(lines[0])}>
          <Icon.Export />
          Save backup
        </Menu.Item>
      )}
      <Menu.Divider />
      {lines.length > 0 && canDelete && (
        <ContextMenu.DeleteItem
          onClick={() =>
            void confirm(
              lines.map((l) => ({ name: `${l.name}, ${timeOf(l.backup)}` })),
            ).then((isSure) => {
              if (isSure) remove(lines.map(({ backup }) => backup));
            })
          }
        />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const menu = Component.renderProp(BackupsMenu);

interface BackupsParams {
  /** The Core whose backups it lists, or none for every linked Core. */
  of?: { cluster: string; name: string };
}

const Backups = ({ of }: Modals.ContentProps<BackupsParams, void>): ReactElement => {
  const { data = [], variant, status } = useBackups();
  const shown = of == null ? data : data.filter(({ core }) => core === of.cluster);
  const list = List.useStaticData<string, Line>({ data: shown.map(lineOf) });
  return (
    <Modal.Frame>
      <Modal.Header icon={<Icon.Core />}>
        {of == null ? "Backups of other Cores" : `Backups of ${of.name}`}
      </Modal.Header>
      <Modal.Body gap="large">
        <Collection.Table<string, Line>
          list={{ ...list, answered: variant !== "loading", status }}
          columns={COLUMNS}
          noun="backups"
          menu={menu}
        >
          {({ key, ...p }) => <BackupItem key={key} {...p} />}
        </Collection.Table>
        <Text.Text level="small" color={9}>
          To restore one, save it, copy it to the new computer, and use this command
          there:
        </Text.Text>
        <Code.Snippet
          label="Restore command"
          code={[["synnax restore <file>"]]}
          primary
        />
      </Modal.Body>
    </Modal.Frame>
  );
};

/** Opens the list of the backups that this Core keeps, of one linked Core or of all. */
export const useBackupsModal = Modals.create(Backups);

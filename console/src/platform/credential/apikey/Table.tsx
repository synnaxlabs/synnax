// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type auth, type resource, TimeStamp } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Credential, User } from "@synnaxlabs/pluto";
import pluralize from "pluralize";
import { createContext, type ReactElement, use, useEffect } from "react";

import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { Expiry } from "@/platform/credential/apikey/expiry";
import { useCreateModal } from "@/platform/credential/apikey/useCreateModal";
import { Modals } from "@/platform/modals";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Created", width: "18rem" },
  { name: "Last used", width: "18rem" },
  { name: "Expires", width: "18rem" },
  { name: "Live sessions", width: "14rem" },
  Collection.MENU_COLUMN,
];

const keyName = (k: auth.apiKey.APIKey): string =>
  k.name === "" ? "Unnamed key" : k.name;

interface DateTextProps {
  time: TimeStamp;
  children?: string;
}

const DateText = ({
  time,
  children = Telem.Text.formatDate(time),
}: DateTextProps): ReactElement => (
  <Text.Text
    color={9}
    variant="numeric"
    overflow="fade"
    title={time.toString("dateTime", "local")}
  >
    {children}
  </Text.Text>
);

const Expires = ({ expires }: Pick<auth.apiKey.APIKey, "expires">): ReactElement => {
  const now = useNow((now) => Expiry.nextChange(expires, now));
  if (expires.equals(TimeStamp.MAX)) return <Text.Text>Never</Text.Text>;
  if (!expires.after(now)) return <Text.Text status="error">Expired</Text.Text>;
  return <DateText time={expires}>{Expiry.describe(expires, now)}</DateText>;
};

const LastUsed = ({ lastUsed }: Pick<auth.apiKey.APIKey, "lastUsed">): ReactElement =>
  lastUsed == null ? (
    <Text.Text color={9} square={false} title="No recorded use">
      -
    </Text.Text>
  ) : (
    <DateText time={lastUsed} />
  );

interface KeyItemProps extends List.ItemProps<auth.apiKey.Key> {
  sessions: number | null;
}

const KeyItem = ({ sessions, ...rest }: KeyItemProps): ReactElement | null => {
  const k = List.useItem<auth.apiKey.Key, auth.apiKey.APIKey>(rest.itemKey);
  const itemClass = Collection.useItemClass(rest.itemKey);
  if (k == null) return null;
  return (
    <Select.Item<auth.apiKey.Key>
      {...rest}
      checkable
      align="center"
      aria-label={keyName(k)}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Text.Text overflow="fade">{keyName(k)}</Text.Text>
        </List.Cell>
        <List.Cell>
          <DateText time={k.created} />
        </List.Cell>
        <List.Cell>
          <LastUsed lastUsed={k.lastUsed} />
        </List.Cell>
        <List.Cell>
          <Expires expires={k.expires} />
        </List.Cell>
        <List.Cell>
          <Text.Text
            color={sessions == null || sessions === 0 ? 9 : undefined}
            variant="numeric"
          >
            {sessions ?? "Unknown"}
          </Text.Text>
        </List.Cell>
        <List.Cell>
          <Collection.MenuButton name={keyName(k)} />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

interface KeyActions {
  canCreate: boolean;
  canDelete: boolean;
  remove: (keys: auth.apiKey.Key[]) => void;
}

/** Deletes the subject's keys as the user's access allows. */
const useKeyActions = (subject: resource.ID): KeyActions => {
  const { data: currentKey } = User.useResultKey({});
  // The Core checks permissions only for another subject's keys.
  const own = currentKey === subject.key;
  const createGranted = Access.useCreateGranted(subject);
  const updateGranted = Access.useUpdateGranted(subject);
  const canCreate = (createGranted && updateGranted) || own;
  const canDelete = Access.useDeleteGranted(subject) || own;
  const query = { subject };
  const refreshKeys = Credential.APIKey.useRefresh();
  const refreshSessions = Credential.Session.useRefresh();
  const invalidateKeys = Credential.APIKey.useInvalidate();
  const invalidateSessions = Credential.Session.useInvalidate();
  // These reads have no live updates, so a change made here fetches them again.
  const del = Credential.APIKey.useDelete({
    afterSuccess: () => {
      refreshKeys(query);
      refreshSessions(query);
    },
  });
  // Drop the answers on unmount so the next mount shows sessions opened or ended since.
  useEffect(
    () => () => {
      invalidateKeys(query);
      invalidateSessions(query);
    },
    [],
  );
  return {
    canCreate,
    canDelete,
    remove: (keys) => keys.forEach((k) => del.update(k)),
  };
};

interface MenuContextValue extends KeyActions {
  /** The live sessions of a key, or null when they are not known. */
  sessionCount: (key: auth.apiKey.Key) => number | null;
}

const ActionsContext = createContext<MenuContextValue | null>(null);
ActionsContext.displayName = "Credential.KeyActions";

const deleteEffect = (counts: (number | null)[]): string => {
  const noun = pluralize("key", counts.length);
  const use = `A program that uses the ${noun} can no longer log in.`;
  const end = "This action cannot be undone.";
  if (counts.includes(null))
    return `This ends every session of the ${noun}. ${use} ${end}`;
  const live = counts.reduce<number>((sum, n) => sum + (n ?? 0), 0);
  if (live === 0) return `${use} ${end}`;
  return `This ends ${pluralize("live session", live, true)}. ${use} ${end}`;
};

const KeysMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  const actions = use(ActionsContext);
  const { getItem } = List.useUtilContext<auth.apiKey.Key, auth.apiKey.APIKey>();
  const items = (getItem?.(keys) ?? []).map((k) => ({ ...k, name: keyName(k) }));
  const confirm = Modals.useConfirmDelete({
    type: "API key",
    plural: "API keys",
    icon: "APIKey",
    description: deleteEffect(items.map((i) => actions?.sessionCount(i.key) ?? null)),
  });
  return (
    <ContextMenu.Menu>
      {items.length > 0 && actions?.canDelete === true && (
        <ContextMenu.DeleteItem
          onClick={() =>
            void confirm(items).then((ok) => {
              if (ok) actions.remove(items.map((i) => i.key));
            })
          }
        />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const menu = Component.renderProp(KeysMenu);

export interface TableProps {
  /** The user or rack whose API keys to manage. */
  subject: resource.ID;
}

/** The subject's API keys, with live sessions, as a searchable table. */
export const Table = ({ subject }: TableProps): ReactElement => {
  const actions = useKeyActions(subject);
  const openCreate = useCreateModal();
  const keys = Credential.APIKey.useResult({ subject });
  const sessions = Credential.Session.useResult({ subject });
  const list = List.useStaticData<auth.apiKey.Key, auth.apiKey.APIKey>({
    data: keys.data ?? [],
  });
  const sessionCount = (key: auth.apiKey.Key): number | null =>
    sessions.variant === "success"
      ? sessions.data.filter((s) => s.credential === key).length
      : null;
  return (
    <ActionsContext value={{ ...actions, sessionCount }}>
      <Collection.Table<auth.apiKey.Key, auth.apiKey.APIKey>
        list={{ ...list, answered: keys.variant !== "loading", status: keys.status }}
        columns={COLUMNS}
        noun="API keys"
        menu={menu}
        createLabel={actions.canCreate ? "Create key" : undefined}
        onCreate={async () => await openCreate({ subject })}
      >
        {({ key, ...p }) => <KeyItem key={key} {...p} sessions={sessionCount(key)} />}
      </Collection.Table>
    </ActionsContext>
  );
};

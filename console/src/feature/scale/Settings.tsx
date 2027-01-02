// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scale, UnexpectedError } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Scale } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { type ReactElement, useRef, useState } from "react";

import { useDeleteModal } from "@/feature/scale/Delete";
import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { Scale as PlatformScale } from "@/platform/scale";
import { UsedBy } from "@/platform/used-by";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Units", width: "15rem" },
  { name: "Serial number", width: "16rem" },
  { name: "Calibration due", width: "22rem" },
  { name: "Used by", width: "14rem" },
];

/** Every scale with its uses, read in one request. */
const QUERY: Scale.ListQuery = { includeUses: true };

const isBlank = (text: string): boolean => text.trim() === "";

interface MissingProps {
  /** What the scale does not have, such as "serial number". */
  name: string;
}

const Missing = ({ name }: MissingProps): ReactElement => (
  <Text.Text level="small" color={9} square={false} title={`No ${name}`}>
    -
  </Text.Text>
);

interface ItemProps extends List.ItemProps<scale.Key> {
  scale: scale.Scale;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** A scale in the table, with its fields under it while it is open. */
const Item = ({ scale: s, ...props }: ItemProps): ReactElement => {
  const canUpdate = Access.useUpdateGranted(scale.resourceID(s.key));
  const { update: rename } = Scale.useRename();
  const due = Scale.useDue(s);
  return (
    <Collection.ExpandableItem
      {...props}
      name={s.name}
      onRename={canUpdate && ((name) => rename({ key: s.key, name }))}
      kind="scale"
      uses={s.uses?.map((id) => ({ id }))}
      details={
        <Scale.Editor scale={s.key} tableActions={<PlatformScale.LoadPoints />} />
      }
      detailsProps={{ "aria-label": `${s.name} fields` }}
    >
      <List.Cell>
        {isBlank(s.rawUnit) && isBlank(s.scaledUnit) ? (
          <Missing name="units" />
        ) : (
          <Scale.Units scale={s} />
        )}
      </List.Cell>
      <List.Cell>
        {isBlank(s.serialNumber) ? (
          <Missing name="serial number" />
        ) : (
          <Text.Text level="small" color={9} overflow="fade">
            {s.serialNumber}
          </Text.Text>
        )}
      </List.Cell>
      <List.Cell>
        {due == null ? (
          <Missing name="due date" />
        ) : (
          <Text.Text
            level="small"
            color={9}
            status={due.overdue ? "warning" : undefined}
          >
            {due.overdue ? `Overdue, ${due.date}` : due.date}
          </Text.Text>
        )}
      </List.Cell>
    </Collection.ExpandableItem>
  );
};

const path = Scale.createFormPath;

interface CreateFormProps {
  /** Called once the table lists the new scale. */
  onCreated: (key: scale.Key) => void;
}

const CreateForm = ({ onCreated }: CreateFormProps): ReactElement => {
  const { close, creating, created } = Collection.useCreate();
  const { form, saveAsync, variant } = Scale.useCreateForm({
    query: null,
    beforeSave: async ({ set }) => {
      const key = uuid.create();
      set(path.key, key);
      creating(key);
      return true;
    },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key == null) throw new UnexpectedError("Scale key is null");
      // The new scale lists at the top, so its fields show to take focus.
      created(key);
      close();
      onCreated(key);
    },
  });
  // A second save would create a second scale, because the Core numbers a taken name.
  const savedRef = useRef(false);
  const save = async (): Promise<void> => {
    if (savedRef.current) return;
    savedRef.current = true;
    savedRef.current = await saveAsync();
  };
  const handleSave = (): void => void save();
  const onKeyDown = Collection.useCreateKeyDown(handleSave);
  return (
    <Collection.CreateFrame>
      <Form.Form<typeof Scale.createFormSchema> {...form}>
        <List.Cell>
          <Flex.Box x align="start" gap="medium">
            <Form.Field path={path.name} showLabel={false} padHelpText={false} grow>
              {(p) => (
                <Input.Text
                  placeholder="Name"
                  aria-label="Scale name"
                  autoFocus
                  full="x"
                  onKeyDown={onKeyDown}
                  {...p}
                />
              )}
            </Form.Field>
            <Collection.CreateActions onSave={handleSave} status={variant} />
          </Flex.Box>
        </List.Cell>
      </Form.Form>
    </Collection.CreateFrame>
  );
};

const SettingsMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  const { getItem } = List.useUtilContext<scale.Key, scale.Scale>();
  const scales = getItem?.(keys) ?? [];
  const ids = scale.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const single = scales.length === 1 ? scales[0] : undefined;
  const openDelete = useDeleteModal();
  return (
    <ContextMenu.Menu>
      {single != null && (
        <Menu.Item
          itemKey="usedBy"
          onClick={() => Dialog.open(UsedBy.dialogID(single.key))}
        >
          <Icon.Link />
          Used by
        </Menu.Item>
      )}
      <Menu.Divider />
      {single != null && canUpdate && (
        <ContextMenu.RenameItem
          onClick={() => Text.edit(List.itemNameID(single.key))}
        />
      )}
      <Menu.Divider />
      {scales.length > 0 && canDelete && (
        <ContextMenu.DeleteItem onClick={() => openDelete({ scales })} />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const menu = Component.renderProp(SettingsMenu);

export interface SettingsProps {
  /** A scale to select, scroll to, and open. */
  selected?: scale.Key;
  /** Called once the page shows the scale in `selected`. */
  onShowSelected?: () => void;
}

/**
 * Every scale, by name, with its units, its sensor, and its uses. A click shows its
 * fields under it to edit in place.
 */
export const Settings = ({ selected, onShowSelected }: SettingsProps): ReactElement => {
  const list = Flux.useList((client) => client.scales, {
    name: "scales",
    query: QUERY,
    pageSize: 1000,
  });
  const records = Scale.useResultList(QUERY);
  const canCreate = Access.useCreateGranted(scale.TYPE_RESOURCE_ID);
  const [opened, setOpened] = useState<ReadonlySet<scale.Key>>(
    () => new Set(selected == null ? [] : [selected]),
  );
  const [prevSelected, setPrevSelected] = useState(selected);
  const byKey = new Map(
    (records.variant === "success" ? records.data : []).map((s) => [s.key, s]),
  );
  const sorted = list.data
    .flatMap((k) => byKey.get(k) ?? [])
    .sort((a, b) => a.name.localeCompare(b.name));
  const setOpen = (key: scale.Key, open: boolean): void =>
    setOpened((prev) => {
      const next = new Set(prev);
      if (open) next.add(key);
      else next.delete(key);
      return next;
    });
  if (selected !== prevSelected) {
    setPrevSelected(selected);
    if (selected != null) setOpen(selected, true);
  }
  return (
    <Collection.Table<scale.Key, scale.Scale>
      list={{
        ...list,
        data: sorted.map((s) => s.key),
        answered: list.answered && records.variant === "success",
      }}
      columns={COLUMNS}
      noun="scales"
      menu={menu}
      createLabel={canCreate ? "Create scale" : undefined}
      create={<CreateForm onCreated={(key) => setOpen(key, true)} />}
      selected={selected}
      onShowSelected={onShowSelected}
    >
      {({ key, ...p }) => {
        const s = byKey.get(p.itemKey);
        if (s == null) return null;
        return (
          <Item
            key={key}
            {...p}
            scale={s}
            open={opened.has(p.itemKey)}
            onOpenChange={(open) => setOpen(p.itemKey, open)}
          />
        );
      }}
    </Collection.Table>
  );
};

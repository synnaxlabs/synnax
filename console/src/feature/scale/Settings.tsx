// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/scale/Settings.css";

import { scale } from "@synnaxlabs/client";
import { Caret } from "@synnaxlabs/lyra/caret";
import { Component } from "@synnaxlabs/lyra/component";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Scale } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { type KeyboardEvent, type ReactElement, useState } from "react";

import { useDeleteModal } from "@/feature/scale/Delete";
import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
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

interface ItemProps extends List.ItemProps<scale.Key> {
  scale: scale.Scale;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** A scale in the table, with its fields under it while it is open. */
const Item = ({ scale: s, open, onOpenChange, ...props }: ItemProps): ReactElement => {
  const canUpdate = Access.useUpdateGranted(scale.resourceID(s.key));
  const { update: rename } = Scale.useRename();
  const due = Scale.useDue(s);
  const itemClass = Collection.useItemClass(s.key);
  const [element, setElement] = useState<HTMLElement | null>(null);
  const handleKeyDown = (ev: KeyboardEvent<HTMLElement>): void => {
    if (ev.target !== ev.currentTarget) return;
    if (ev.key === "ArrowRight") onOpenChange(true);
    else if (ev.key === "ArrowLeft") onOpenChange(false);
    else return;
    ev.preventDefault();
  };
  return (
    <>
      <Select.Item<scale.Key>
        {...props}
        ref={setElement}
        checkable
        align="center"
        aria-label={s.name}
        aria-expanded={open}
        tabIndex={0}
        onKeyDown={handleKeyDown}
        onActivate={() => onOpenChange(!open)}
        className={itemClass}
      >
        <List.Cells>
          <List.Cell>
            <Flex.Box x align="center" gap="small">
              <Caret.Animated enabled={open} enabledLoc="bottom" disabledLoc="right" />
              <Text.MaybeEditable
                id={List.itemNameID(s.key)}
                value={s.name}
                onChange={canUpdate && ((name) => rename({ key: s.key, name }))}
                allowDoubleClick={false}
                overflow="fade"
              />
            </Flex.Box>
          </List.Cell>
          <List.Cell>
            <Scale.Units scale={s} />
          </List.Cell>
          <List.Cell>
            <Text.Text level="small" color={9} overflow="fade">
              {s.serialNumber}
            </Text.Text>
          </List.Cell>
          <List.Cell>
            {due != null && (
              <Text.Text
                level="small"
                color={9}
                status={due.overdue ? "warning" : undefined}
              >
                {due.overdue ? `Overdue, ${due.date}` : due.date}
              </Text.Text>
            )}
          </List.Cell>
          <List.Cell>
            <UsedBy.Popover
              itemKey={s.key}
              kind="scale"
              uses={s.uses?.map((id) => ({ id }))}
              anchor={element}
            />
          </List.Cell>
        </List.Cells>
      </Select.Item>
      {open && (
        // A right click in the fields keeps the browser's menu, not the settings menu.
        <div
          role="region"
          aria-label={`${s.name} fields`}
          className={CSS.BE("scale-settings", "fields")}
          onContextMenu={(ev) => ev.stopPropagation()}
        >
          <Scale.Editor scale={s.key} tableActions={<PlatformScale.LoadPoints />} />
        </div>
      )}
    </>
  );
};

const NEW_RANGE = { lower: 0, upper: 10 };

interface CreateFormProps {
  onCreated: (key: scale.Key) => void;
}

const CreateForm = ({ onCreated }: CreateFormProps): ReactElement => {
  const { close, creating, created } = Collection.useCreate();
  const { updateAsync, variant } = Scale.useCreate();
  const handleError = Status.useErrorHandler();
  const [name, setName] = useState("");
  const handleSave = (): void => {
    const trimmed = name.trim();
    if (trimmed === "" || variant === "loading") return;
    const key = uuid.create();
    creating(key);
    handleError(async () => {
      if (
        (await updateAsync({ key, ...Scale.createDraft(trimmed, "V", NEW_RANGE) })) ===
        false
      )
        return;
      created(key);
      close();
      onCreated(key);
    }, "Failed to create scale");
  };
  const onKeyDown = Collection.useCreateKeyDown(handleSave);
  return (
    <Collection.CreateFrame>
      <Flex.Box x align="center" gap="medium">
        <Input.Text
          value={name}
          onChange={setName}
          placeholder="Scale name"
          aria-label="Scale name"
          autoFocus
          grow
          onKeyDown={onKeyDown}
        />
        <Collection.CreateActions onSave={handleSave} status={variant} />
      </Flex.Box>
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
    .flatMap((k) => {
      const s = byKey.get(k);
      return s == null ? [] : [s];
    })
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

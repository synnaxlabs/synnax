// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/text/Settings.css";

import { text } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Component } from "@synnaxlabs/lyra/component";
import type { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Color, Flux, Text as PText } from "@synnaxlabs/pluto";
import { compare, deep, uuid } from "@synnaxlabs/x";
import { createContext, type ReactElement, use } from "react";

import { Collection } from "@/platform/collection";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

const COLUMNS: List.Column[] = [
  { name: "Name", width: "minmax(24rem, 1fr)" },
  { name: "Size", width: "17rem", field: true },
  { name: "Weight", width: "44rem", field: true },
  { name: "Color", width: "32rem" },
];

/** Puts the largest text first, and the bolder of two styles of one size. */
const inOrder = compare.chain<text.Style>(
  compare.reverse(compare.by((s) => s.size, compare.numbers)),
  compare.reverse(compare.by((s) => s.weight, compare.numbers)),
  compare.by((s) => s.name),
);

/** @returns whether a stored built-in differs from its shipped name or look. */
const edited = (stored: text.Style, shipped: text.Style): boolean =>
  stored.name !== shipped.name ||
  stored.size !== shipped.size ||
  stored.weight !== shipped.weight ||
  !deep.equal(stored.color, shipped.color);

/** The built-in text styles as Synnax ships them, by key. */
const ShippedContext = createContext<Map<text.Key, text.Style>>(new Map());
ShippedContext.displayName = "Text.Shipped";

/** Draws a name in the size of its style. */
const nameStyle = ({ size }: text.Style): PCSS.VarProperties => ({
  "--pluto-text-style-size": `${size}px`,
});

// The list drops a deleted style only at its next frame, and a render before then must
// not mount the form of that style.
const Item = (props: List.ItemProps<text.Key>): ReactElement | null => {
  const stored = List.useItem<text.Key, text.Style>(props.itemKey);
  const tombstone = PText.useTombstone({ key: props.itemKey });
  if (stored == null || tombstone != null) return null;
  return (
    <PText.Editor itemKey={props.itemKey}>
      <ItemContent {...props} stored={stored} />
    </PText.Editor>
  );
};

interface ItemContentProps extends List.ItemProps<text.Key> {
  stored: text.Style;
}

const ItemContent = ({ stored, ...props }: ItemContentProps): ReactElement => {
  const { itemKey } = props;
  const builtin = use(ShippedContext).get(itemKey);
  const { value, onChange } = Form.useField<string>(PText.formPath.name);
  const canUpdate = Access.useUpdateGranted(text.resourceID(itemKey));
  const [color] = Color.useValues([stored.color]);
  const itemClass = Collection.useItemClass(itemKey);
  return (
    <Select.Item<text.Key>
      {...props}
      checkable
      align="center"
      aria-label={stored.name}
      className={itemClass}
    >
      <List.Cells>
        <List.Cell>
          <Flex.Box x align="center" gap="medium">
            <Text.MaybeEditable
              id={List.itemNameID(itemKey)}
              value={value}
              onChange={canUpdate && onChange}
              allowDoubleClick={false}
              overflow="fade"
              weight={stored.weight}
              color={color}
              className={CSS.BE("text-settings", "name")}
              style={nameStyle(stored)}
            />
            {builtin != null && <Badge.Badge>Built-in</Badge.Badge>}
            {builtin != null && edited(stored, builtin) && (
              <Tooltip.Dialog location="bottom">
                <Text.Text level="small">
                  This built-in text style differs from the one that Synnax ships.
                </Text.Text>
                <Badge.Badge status="warning">Edited</Badge.Badge>
              </Tooltip.Dialog>
            )}
          </Flex.Box>
        </List.Cell>
        <List.Cell>
          <PText.SizeField showLabel={false} padHelpText={false} />
        </List.Cell>
        <List.Cell>
          <PText.WeightField showLabel={false} padHelpText={false} />
        </List.Cell>
        <List.Cell>
          <PText.ColorField showLabel={false} />
        </List.Cell>
      </List.Cells>
    </Select.Item>
  );
};

const path = PText.createFormPath;

const CreateStyle = (): ReactElement => {
  const { creating, created } = Collection.useCreate();
  const { form, save, variant } = PText.useCreateForm({
    query: null,
    beforeSave: async ({ set }) => {
      const key = uuid.create();
      set(path.key, key);
      creating(key);
      return true;
    },
    afterSave: ({ value }) => {
      const { key } = value();
      if (key != null) created(key);
    },
  });
  const handleSave = (): void => {
    if (variant !== "loading") save();
  };
  const onKeyDown = Collection.useCreateKeyDown(handleSave);
  return (
    <Form.Form<typeof PText.createFormSchema> {...form}>
      <Collection.CreateFrame>
        <List.Cell>
          <Form.Field path={path.name} showLabel={false} padHelpText={false}>
            {(p) => (
              <Input.Text
                placeholder="Text style name"
                aria-label="Text style name"
                autoFocus
                full="x"
                onKeyDown={onKeyDown}
                {...p}
              />
            )}
          </Form.Field>
        </List.Cell>
        <List.Cell>
          <PText.SizeField showLabel={false} padHelpText={false} />
        </List.Cell>
        <List.Cell>
          <PText.WeightField showLabel={false} padHelpText={false} />
        </List.Cell>
        <List.Cell>
          <Flex.Box x align="center" justify="between">
            <PText.ColorField showLabel={false} />
            <Collection.CreateActions onSave={handleSave} status={variant} />
          </Flex.Box>
        </List.Cell>
      </Collection.CreateFrame>
    </Form.Form>
  );
};

const SettingsMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
  const { getItem } = List.useUtilContext<text.Key, text.Style>();
  const shipped = use(ShippedContext);
  const styles = getItem?.(keys) ?? [];
  const ids = text.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const deletable = styles.filter((s) => !shipped.has(s.key));
  const confirm = Modals.useConfirmDelete({ type: "Text style", icon: "TextStyle" });
  const { update: remove } = PText.useDelete({
    beforeUpdate: async () => await confirm(deletable),
  });
  const { update: restore } = PText.useRestore();
  const single = styles.length === 1 ? styles[0] : undefined;
  const restorable = styles.flatMap((s) => {
    const builtin = shipped.get(s.key);
    return builtin != null && edited(s, builtin) ? [builtin] : [];
  });
  return (
    <ContextMenu.Menu>
      {single != null && canUpdate && (
        <ContextMenu.RenameItem
          onClick={() => Text.edit(List.itemNameID(single.key))}
        />
      )}
      {restorable.length > 0 && canUpdate && (
        <Menu.Item
          itemKey="restore"
          onClick={() => restorable.forEach((s) => restore(s))}
        >
          <Icon.Reset />
          Restore default
        </Menu.Item>
      )}
      <Menu.Divider />
      {deletable.length > 0 && canDelete && (
        <ContextMenu.DeleteItem onClick={() => remove(deletable.map((s) => s.key))} />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const menu = Component.renderProp(SettingsMenu);

/**
 * Every text style, largest first, with its name in its own look. Each line edits its
 * style in place, and the menu restores built-ins or deletes other styles.
 */
export const Settings = (): ReactElement => {
  const list = Flux.useList((client) => client.textStyles, {
    name: "text styles",
    query: {},
    pageSize: 1000,
  });
  const records = PText.useResultList({});
  const builtins = PText.useResultBuiltins({});
  const canCreate = Access.useCreateGranted(text.TYPE_RESOURCE_ID);
  const byKey = new Map(
    (records.variant === "success" ? records.data : []).map((s) => [s.key, s]),
  );
  const shipped = new Map(
    (builtins.variant === "success" ? builtins.data : []).map((s) => [s.key, s]),
  );
  const sorted = list.data
    .flatMap((k) => {
      const s = byKey.get(k);
      return s == null ? [] : [s];
    })
    .sort(inOrder);
  return (
    <ShippedContext value={shipped}>
      <Collection.Table<text.Key, text.Style>
        list={{
          ...list,
          data: sorted.map((s) => s.key),
          answered: list.answered && records.variant === "success",
        }}
        columns={COLUMNS}
        noun="text styles"
        menu={menu}
        createLabel={canCreate ? "Create text style" : undefined}
        create={<CreateStyle />}
      >
        {({ key, ...p }) => <Item key={key} {...p} />}
      </Collection.Table>
    </ShippedContext>
  );
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { ICD as PICD, Panel } from "@synnaxlabs/pluto";
import { type payload, uuid } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";
import type { z } from "zod";

import { useUses } from "@/feature/icd/editor/useUses";
import { ContextMenu as PlatformContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";

const FORMAT_ICONS: Record<payload.Format, ReactElement> = {
  binary: <Icon.Binary />,
  text: <Icon.Text />,
  json: <Icon.JSON />,
};

const describeIdentifier = ({
  identifier,
  fields,
}: icd.BinaryPayload): string | null => {
  if (identifier == null) return null;
  switch (identifier.type) {
    case "can":
      return `CAN ${ICD.formatHex(identifier.id)}`;
    case "field": {
      const field = fields.find(({ key }) => key === identifier.field);
      return field == null ? null : `${field.name} = ${identifier.value.value}`;
    }
  }
};

const describeMatch = ({ payload }: icd.Message): string | null => {
  switch (payload.format) {
    case "binary":
      return describeIdentifier(payload);
    case "text":
      return payload.prefix === "" ? null : payload.prefix;
    case "json":
      return null;
  }
};

/** @returns a one-line summary of how frames match a message and what it holds. */
const describe = (message: icd.Message): string => {
  const fields = pluralize("field", message.payload.fields.length, true);
  const match = describeMatch(message);
  return match == null ? fields : `${match} · ${fields}`;
};

/** @returns "<name> copy", numbered from 2 while taken holds it. */
const copyName = (name: string, taken: Set<string>): string => {
  const base = `${name} copy`;
  let copy = base;
  for (let i = 2; taken.has(copy); i++) copy = `${base} ${i}`;
  return copy;
};

const Item = (props: List.ItemRenderProps<string>): ReactElement | null => {
  const path = PICD.formPath.messages[props.itemKey];
  const message = Form.useFieldValue(path, { optional: true });
  const status = Form.useStatuses(path).at(0);
  const { set, mode } = Form.useContext();
  if (message == null) return null;
  return (
    <Select.Item {...props} justify="between" align="center" gap="small">
      <Flex.Box x align="center" gap="small" className={CSS.BE("icd-message", "label")}>
        {FORMAT_ICONS[message.payload.format]}
        <Flex.Box y gap="tiny" className={CSS.BE("icd-message", "text")}>
          <Text.MaybeEditable
            id={List.itemNameID(props.itemKey)}
            value={message.name}
            onChange={mode !== "preview" && ((name) => set(path.name, name))}
            allowDoubleClick={false}
            weight={500}
            overflow="fade"
          />
          <Text.Text level="small" color={8} overflow="fade">
            {describe(message)}
          </Text.Text>
        </Flex.Box>
      </Flex.Box>
      {status != null && <Status.Indicator variant={status.variant} />}
    </Select.Item>
  );
};

const REMOVE_ONE_DESCRIPTION =
  "A task that uses it shows an error until someone changes the task.";
const REMOVE_MANY_DESCRIPTION =
  "A task that uses one of them shows an error until someone changes the task.";

interface ContextMenuProps extends Menu.ContextMenuMenuProps {
  onDuplicate: (keys: string[]) => void;
  onRemove: (keys: string[]) => void;
}

const ContextMenu = ({
  keys,
  target,
  onDuplicate,
  onRemove,
}: ContextMenuProps): ReactElement => {
  const { mode } = Form.useContext();
  return (
    <PlatformContextMenu.Menu>
      {mode !== "preview" && keys.length > 0 && (
        <>
          {keys.length === 1 && (
            <PlatformContextMenu.RenameItem
              onClick={() => Text.edit(List.itemNameID(keys[0]), target)}
            />
          )}
          <Menu.Item itemKey="duplicate" onClick={() => onDuplicate(keys)}>
            <Icon.Copy />
            Duplicate
          </Menu.Item>
          <Menu.Divider />
          <PlatformContextMenu.RemoveItem onClick={() => onRemove(keys)} />
          <Menu.Divider />
        </>
      )}
      <PlatformContextMenu.ReloadConsoleItem />
    </PlatformContextMenu.Menu>
  );
};

export interface MessagesProps {
  /** The keys of the selected messages. The editor shows the first. */
  selected: string[];
  onSelect: (keys: string[]) => void;
  onAdd: () => void;
  /** The values of the ICD without the edits the form holds because they fail. */
  savable: () => z.infer<typeof PICD.formSchema>;
}

/**
 * Lists the messages of the ICD and adds them. Shift selects a range and Cmd toggles a
 * message. The context menu renames a message, and duplicates or removes the selected
 * messages. A remove asks first when tasks use the ICD. Each copy follows its message,
 * named "<name> copy". A copy leaves out each edit that the form holds because it
 * fails, so the copy saves.
 */
export const Messages = ({
  selected,
  onSelect,
  onAdd,
  savable,
}: MessagesProps): ReactElement => {
  const messages = Form.useFieldList(PICD.formPath.messages);
  const { mode, get, set, batch, insert } = Form.useContext();
  const menuProps = Menu.useContextMenu();
  const { key: icdKey } = Panel.useTabResource();
  const uses = useUses(icdKey);
  const confirm = ICD.useConfirm();
  const handleRemove = async (keys: string[]): Promise<void> => {
    // Uses that did not load can hold tasks, so the remove asks then too.
    if (uses?.length !== 0) {
      const name = get<string>(PICD.formPath.messages[keys[0]].name, {
        optional: true,
      })?.value;
      let shown = pluralize("message", keys.length, true);
      if (keys.length === 1)
        shown = name == null || name.trim() === "" ? "this message" : name;
      const confirmed = await confirm({
        icd: { key: icdKey, name: get<string>(PICD.formPath.name).value },
        title: `ICD.Remove ${pluralize("message", keys.length)}`,
        message: `Remove ${shown}?`,
        description:
          keys.length === 1 ? REMOVE_ONE_DESCRIPTION : REMOVE_MANY_DESCRIPTION,
        confirm: { label: "Remove" },
      });
      if (confirmed !== true) return;
    }
    let next: string[] = [];
    batch(() => {
      ICD.removeReplies({ get, set }, keys);
      next = messages.remove(keys);
    });
    onSelect(next.slice(0, 1));
  };
  const handleDuplicate = (keys: string[]) => {
    const current = savable().messages;
    const taken = new Set(current.map(({ name }) => name));
    const copies: string[] = [];
    batch(() => {
      for (const message of current) {
        if (!keys.includes(message.key)) continue;
        const name = copyName(message.name, taken);
        taken.add(name);
        const key = uuid.create();
        insert(PICD.formPath.messages, { ...message, key, name }, message.key);
        copies.push(key);
      }
    });
    onSelect(copies);
  };
  return (
    <Flex.Box y empty grow className={CSS.BE("icd-editor", "messages")}>
      <Menu.ContextMenu
        {...menuProps}
        menu={(p) => (
          <ContextMenu
            {...p}
            onDuplicate={handleDuplicate}
            onRemove={(keys) => void handleRemove(keys)}
          />
        )}
      >
        <Select.Frame<string, icd.Message>
          multiple
          data={messages.data}
          value={selected}
          onChange={onSelect}
          replaceOnSingle
          allowNone={false}
        >
          <List.Scroll
            full="y"
            className={menuProps.className}
            onContextMenu={menuProps.open}
          >
            <List.Items<string>
              emptyContent={
                <Text.Text center level="small" color={9}>
                  No messages
                </Text.Text>
              }
            >
              {({ key, ...p }) => <Item key={key} {...p} />}
            </List.Items>
          </List.Scroll>
        </Select.Frame>
      </Menu.ContextMenu>
      {mode !== "preview" && (
        <Button.CreateListItem size="small" onClick={onAdd}>
          Add message
        </Button.CreateListItem>
      )}
    </Flex.Box>
  );
};

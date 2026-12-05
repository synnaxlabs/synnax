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
import type { payload } from "@synnaxlabs/x";
import pluralize from "pluralize";
import type { ReactElement } from "react";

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

const Item = (props: List.ItemRenderProps<string>): ReactElement | null => {
  const path = PICD.formPath.messages[props.itemKey];
  const message = Form.useFieldValue(path, { optional: true });
  const status = Form.useStatuses(path).at(0);
  if (message == null) return null;
  return (
    <Select.Item {...props} justify="between" align="center" gap="small">
      <Flex.Box x align="center" gap="small" className={CSS.BE("icd-message", "label")}>
        {FORMAT_ICONS[message.payload.format]}
        <Flex.Box y gap="tiny" className={CSS.BE("icd-message", "text")}>
          <Text.Text weight={500} overflow="fade">
            {message.name}
          </Text.Text>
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
  "A task that reads it shows a warning until someone changes the task.";
const REMOVE_MANY_DESCRIPTION =
  "A task that reads one of them shows a warning until someone changes the task.";

interface ContextMenuProps extends Menu.ContextMenuMenuProps {
  onRemove: (keys: string[]) => void;
}

const ContextMenu = ({ keys, onRemove }: ContextMenuProps): ReactElement => {
  const { mode } = Form.useContext();
  return (
    <PlatformContextMenu.Menu>
      {mode !== "preview" && keys.length > 0 && (
        <>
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
}

/**
 * Lists the messages of the ICD and adds them. Shift selects a range and Cmd toggles a
 * message. The context menu removes the selected messages, and asks first when tasks
 * use the ICD.
 */
export const Messages = ({
  selected,
  onSelect,
  onAdd,
}: MessagesProps): ReactElement => {
  const { data, remove } = Form.useFieldList(PICD.formPath.messages);
  const { mode, get } = Form.useContext();
  const menuProps = Menu.useContextMenu();
  const { key } = Panel.useTabResource();
  const uses = useUses(key);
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
        icd: { key, name: get<string>(PICD.formPath.name).value },
        title: `ICD.Remove ${pluralize("message", keys.length)}`,
        message: `Remove ${shown}?`,
        description:
          keys.length === 1 ? REMOVE_ONE_DESCRIPTION : REMOVE_MANY_DESCRIPTION,
        confirm: { label: "Remove" },
      });
      if (confirmed !== true) return;
    }
    onSelect(remove(keys).slice(0, 1));
  };
  return (
    <Flex.Box y empty grow className={CSS.BE("icd-editor", "messages")}>
      <Menu.ContextMenu
        {...menuProps}
        menu={(p) => (
          <ContextMenu {...p} onRemove={(keys) => void handleRemove(keys)} />
        )}
      >
        <Select.Frame<string, icd.Message>
          multiple
          data={data}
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

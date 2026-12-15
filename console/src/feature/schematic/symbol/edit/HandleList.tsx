// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import { xy } from "@synnaxlabs/x";

import { Group } from "@/feature/schematic/symbol/edit/Group";
import { SIDE_ICONS } from "@/feature/schematic/symbol/edit/HandleInspector";
import { Scroll } from "@/feature/schematic/symbol/edit/Scroll";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;

interface HandleListItemProps extends List.ItemRenderProps<string> {}

const HandleListItem = (props: HandleListItemProps) => {
  const { itemKey, index } = props;
  const entry = path.data.handles[itemKey];
  const handle = Form.useFieldValue(entry);
  const { remove } = Form.useFieldListUtils(path.data.handles);
  if (handle == null) return null;
  const scaledPos = xy.scale(handle.position, 100);
  return (
    <Select.Item
      {...props}
      justify="between"
      className={CSS.B("schematic-handle-list-item")}
    >
      <Flex.Box x align="center" gap="small">
        <Text.Text level="small" color={9}>
          {SIDE_ICONS[handle.orientation]}
        </Text.Text>
        <Flex.Box y gap={0}>
          <Text.Text level="small">Handle {index + 1}</Text.Text>
          <Text.Text level="small" color={9}>
            {Math.round(scaledPos.x)}% across, {Math.round(scaledPos.y)}% down
          </Text.Text>
        </Flex.Box>
      </Flex.Box>
      <Button.Button
        onClick={(e) => {
          e.stopPropagation();
          remove(itemKey);
        }}
        size="small"
        variant="text"
        tooltip="Remove handle"
        aria-label="Remove handle"
        reveal
      >
        <Icon.Close />
      </Button.Button>
    </Select.Item>
  );
};

interface HandleListProps extends Input.Control<string | undefined> {
  onAddHandle: () => void;
}

export const HandleList = ({ value, onChange, onAddHandle }: HandleListProps) => {
  const { data } = Form.useFieldList(path.data.handles);
  return (
    <Group
      title="Handles"
      noun="handle"
      count={data.length}
      onAdd={onAddHandle}
      className={CSS.B("schematic-handle-list")}
    >
      <Select.Frame
        value={value}
        onChange={onChange}
        data={data}
        closeDialogOnSelect={false}
        cursor="selection"
      >
        <Scroll y gap={1}>
          <List.Items<string>>
            {({ key, index }) => (
              <HandleListItem key={key} itemKey={key} index={index} />
            )}
          </List.Items>
        </Scroll>
      </Select.Frame>
    </Group>
  );
};

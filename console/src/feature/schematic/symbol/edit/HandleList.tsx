// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import type { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Schematic } from "@synnaxlabs/pluto";
import { xy } from "@synnaxlabs/x";

import { SIDE_ICONS } from "@/feature/schematic/symbol/edit/HandleInspector";
import { RemoveButton } from "@/feature/schematic/symbol/edit/RemoveButton";
import { SelectGroup } from "@/feature/schematic/symbol/edit/SelectGroup";

const path = Schematic.Symbol.formPath;

interface HandleListItemProps extends List.ItemRenderProps<string> {}

const HandleListItem = (props: HandleListItemProps) => {
  const { itemKey, index } = props;
  const entry = path.data.handles[itemKey];
  const handle = Form.useFieldValue(entry);
  const { remove } = Form.useFieldListUtils(path.data.handles);
  if (handle == null) return null;
  const Side = SIDE_ICONS[handle.orientation];
  const scaledPos = xy.scale(handle.position, 100);
  return (
    <Select.Item {...props} justify="between">
      <Flex.Box x align="center" gap="small">
        <Text.Text level="small" color={9}>
          <Side />
        </Text.Text>
        <Flex.Box y gap={0}>
          <Text.Text level="small">Handle {index + 1}</Text.Text>
          <Text.Text level="small" color={9}>
            {Math.round(scaledPos.x)}% across, {Math.round(scaledPos.y)}% down
          </Text.Text>
        </Flex.Box>
      </Flex.Box>
      <RemoveButton label="Remove handle" onClick={() => remove(itemKey)} />
    </Select.Item>
  );
};

interface HandleListProps extends Input.Control<string | undefined> {
  onAddHandle: () => void;
}

export const HandleList = ({ value, onChange, onAddHandle }: HandleListProps) => {
  const { data } = Form.useFieldList(path.data.handles);
  return (
    <SelectGroup
      title="Handles"
      noun="handle"
      data={data}
      value={value}
      onChange={onChange}
      onAdd={onAddHandle}
    >
      {({ key, index }) => <HandleListItem key={key} itemKey={key} index={index} />}
    </SelectGroup>
  );
};

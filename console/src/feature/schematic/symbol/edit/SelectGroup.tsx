// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { Group, type GroupProps } from "@/feature/schematic/symbol/edit/Group";
import { CSS } from "@/platform/css";

interface ScrollProps extends Pick<List.ScrollProps, "children"> {}

// A focusable scroll whose keys move the selection of the frame around it.
const Scroll = (props: ScrollProps): ReactElement => (
  <List.Scroll
    y
    gap={1}
    tabIndex={0}
    className={CSS.BE("schematic", "list")}
    {...Select.useKeyboard()}
    {...props}
  />
);

export interface SelectGroupProps
  extends
    Pick<GroupProps, "title" | "noun" | "onAdd">,
    Input.Control<string | undefined>,
    Pick<List.ItemsProps<string>, "children"> {
  data: string[];
}

/** A group of items of the symbol, where a click or the arrow keys pick one. */
export const SelectGroup = ({
  data,
  value,
  onChange,
  children,
  ...rest
}: SelectGroupProps): ReactElement => (
  <Group {...rest} count={data.length}>
    <Select.Frame
      value={value}
      onChange={onChange}
      data={data}
      closeDialogOnSelect={false}
      cursor="selection"
    >
      <Scroll>
        <List.Items<string>>{children}</List.Items>
      </Scroll>
    </Select.Frame>
  </Group>
);

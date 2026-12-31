// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@/component";
import type { List } from "@/list";
import { Item } from "@/select/Item";
import { Text } from "@/text";

export interface TestEntry {
  key: string;
  name: string;
}

export const TEST_DATA: TestEntry[] = [
  { key: "1", name: "First Item" },
  { key: "2", name: "Second Item" },
  { key: "3", name: "Third Item" },
];

/** Renders an item of {@link TEST_DATA} as "<name> Option". */
export const renderTestItem = Component.renderProp((props: List.ItemProps<string>) => {
  const item = TEST_DATA.find((i) => i.key === props.itemKey);
  return (
    <Item {...props}>
      <Text.Text>{item?.name} Option</Text.Text>
    </Item>
  );
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { List } from "@/list";

/** Renders an item of a list of string keys as its key, with the key as its id. */
export const renderKeyItem = ({
  key,
  ...rest
}: List.ItemProps<string>): ReactElement => (
  <List.Item key={key} {...rest} id={rest.itemKey}>
    {key}
  </List.Item>
);

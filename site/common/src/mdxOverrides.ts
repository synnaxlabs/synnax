// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import pre from "./code/Block.astro";
import Details from "./details/Details.astro";
import table from "./table/Table.astro";
import { Text } from "./text";

export const mdxOverrides = {
  pre,
  table,
  h1: Text.factory({ level: "h1", includeAnchor: true }),
  h2: Text.factory({ level: "h2", includeAnchor: true }),
  h3: Text.factory({ level: "h3", includeAnchor: true }),
  details: Details,
};

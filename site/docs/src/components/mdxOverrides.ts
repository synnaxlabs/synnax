// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import pre from "@synnaxlabs/site-common/code/Block.astro";
import Details from "@synnaxlabs/site-common/details/Details.astro";
import table from "@synnaxlabs/site-common/table/Table.astro";
import { Text } from "@synnaxlabs/site-common/text";

export const mdxOverrides = {
  pre,
  table,
  h1: Text.factory({ level: "h1", includeAnchor: true }),
  h2: Text.factory({ level: "h2", includeAnchor: true }),
  h3: Text.factory({ level: "h3", includeAnchor: true }),
  details: Details,
};

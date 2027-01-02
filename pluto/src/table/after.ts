// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";

/**
 * @returns the table after an edit that is not dispatched yet. A dispatch encodes the
 * field names in a path, and the reducer takes only the encoded ones.
 */
export const after = (t: table.Table, actions: table.Action[]): table.Table =>
  table.reduceAll(
    t,
    actions.map((action) => table.encode(t, action)),
  ).next;

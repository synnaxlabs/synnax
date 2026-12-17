// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Store } from "@synnaxlabs/lyra/store";

/** DragOver holds the key of the cell under a drag that the table can drop. */
export const DragOver = Store.createMembership("Table.DragOver");

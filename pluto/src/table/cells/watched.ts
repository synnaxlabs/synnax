// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";

/** Watched tells each readout that the table reports its problems for it. */
export const [Watched, useWatched] = context.create<boolean>({
  defaultValue: false,
  displayName: "Table.Watched",
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { READ_TYPE, WRITE_TYPE } from "@/feature/serial/task/types";
import { Panel } from "@/platform/panel";
import type { Task } from "@/platform/task";

export { COMMANDS, INTEGRATION } from "@/feature/serial/task/integration";
export * from "@/feature/serial/task/types";

export const FORMS: Task.Forms = {
  [READ_TYPE]: Panel.lazyComponent(() => import("@/feature/serial/task/Read"), "Read"),
  [WRITE_TYPE]: Panel.lazyComponent(
    () => import("@/feature/serial/task/Write"),
    "Write",
  ),
};

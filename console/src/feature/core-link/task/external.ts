// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { COPY_TYPE } from "@/feature/core-link/task/types";
import { Panel } from "@/platform/panel";
import type { Task } from "@/platform/task";

export * from "@/feature/core-link/task/commands";
export * from "@/feature/core-link/task/create";
export * from "@/feature/core-link/task/integration";
export * from "@/feature/core-link/task/types";

export const FORMS: Task.Forms = {
  [COPY_TYPE]: Panel.lazyComponent(
    () => import("@/feature/core-link/task/Copy"),
    "Copy",
  ),
};

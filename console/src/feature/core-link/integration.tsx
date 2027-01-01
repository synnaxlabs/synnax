// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import type { Task } from "@/platform/task";

/** Names the tasks that back up linked Cores. No form creates one. */
export const INTEGRATION: Task.Integration = {
  prefix: "link",
  name: "Linked Core",
  icon: <Icon.Core />,
  selectables: [],
};

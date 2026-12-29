// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { deep } from "@synnaxlabs/x";

import { Task } from "@/platform/task";

/**
 * The name that deploying gives a new channel at the path. Undefined until the name of
 * the entry is known, which takes the device of the entry.
 */
export const usePlannedName = (
  path: deep.Target<channel.Key>,
  name: string | undefined,
): string | undefined => {
  const planned = Task.usePlannedChannelName(path, name ?? "");
  return name == null ? undefined : planned;
};

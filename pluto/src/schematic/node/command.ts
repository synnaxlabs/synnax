// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";

/**
 * @returns the config with its command channel set to key. A config that can be
 * disabled is disabled with no command channel, and enabled with one.
 */
export const withCommand = <C extends { commandChannel: channel.Key }>(
  config: C,
  key: channel.Key,
): C =>
  "disabled" in config
    ? { ...config, commandChannel: key, disabled: key === 0 }
    : { ...config, commandChannel: key };

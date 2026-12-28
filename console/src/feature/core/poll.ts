// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation, Synnax as Client } from "@synnaxlabs/client";

import { Core } from "@/platform/core";

/** Reads the state of the service of the Core. */
export const retrieveInfo = async (client: Client): Promise<installation.Info | null> =>
  await client.installation.retrieve();

/** @returns the state of the service of the Core, or null when there is none yet. */
export const useInfo = (): installation.Info | null => Core.usePoll(retrieveInfo).data;

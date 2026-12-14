// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createContext, useContext } from "react";

/** The name of the channel that deploying creates for each task channel, by key. */
export const PlannedNames = createContext<ReadonlyMap<string, string>>(new Map());
PlannedNames.displayName = "Modbus.PlannedNames";

/**
 * @returns the name of the channel that deploying creates for the task channel with
 * key, or undefined when it keeps a channel or the plan is not done.
 */
export const usePlannedName = (key: string): string | undefined =>
  useContext(PlannedNames).get(key);

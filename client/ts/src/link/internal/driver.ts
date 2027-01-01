// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { semver } from "@synnaxlabs/x";

/**
 * @returns whether the Driver needs no update to the release of its Core. A Driver that
 * has a newer patch than its Core keeps it, as its own update does.
 */
export const isCurrent = (driver: string, core: string): boolean =>
  semver.equal(driver, core, { patchIgnored: true }) && !semver.older(driver, core);

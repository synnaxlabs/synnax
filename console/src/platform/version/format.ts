// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { isDev } from "@/platform/version/build";

const DEV_PREFIX = "0.0.0-dev.";

/**
 * Formats a version for display. A dev build has no release number, so it shows the
 * commit it was built from, when the build recorded one.
 */
export const format = (version: string): string => {
  if (!isDev(version)) return `v${version}`;
  if (!version.startsWith(DEV_PREFIX)) return "dev build";
  return `dev build ${version.slice(DEV_PREFIX.length)}`;
};

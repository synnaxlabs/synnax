// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { semver } from "@synnaxlabs/x";

const isValid = (version: string): boolean =>
  semver.versionZ.safeParse(version).success;

// A 0.0 major.minor marks a development build, which pairs with anything.
const isDev = (version: string): boolean => version.startsWith("0.0.");

/**
 * @returns whether two parts of Synnax, such as a Driver and a Core, work together.
 * Their major and minor versions must match, and a version that is not valid matches
 * none.
 */
export const isCompatible = (a: string, b: string): boolean =>
  isDev(a) ||
  isDev(b) ||
  (isValid(a) && isValid(b) && semver.equal(a, b, { patchIgnored: true }));

/** @returns whether a is newer than b. A version that is not valid is the oldest. */
export const isNewer = (a: string, b: string): boolean =>
  isValid(a) && (!isValid(b) || semver.newer(a, b));

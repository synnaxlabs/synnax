// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { features } from "web-features";

/**
 * The oldest version of each browser that the published packages support, by its
 * Browserslist name and its web-features key. The client docs list the same versions.
 */
const MINIMUMS: [browserslist: string, webFeatures: string, version: string][] = [
  ["chrome", "chrome", "122"],
  ["and_chr", "chrome_android", "122"],
  ["edge", "edge", "122"],
  ["firefox", "firefox", "127"],
  ["safari", "safari", "17.4"],
  ["ios_saf", "safari_ios", "17.4"],
];

/** The minimum browsers as a Browserslist query. */
export const BROWSERS = MINIMUMS.map(
  ([browser, , version]) => `${browser} >= ${version}`,
).join(", ");

/** Every feature that became Baseline in this year or before runs in the minimums. */
export const BASELINE_YEAR = 2023;

// web-features marks a version it only knows an upper limit for with "≤".
const parseVersion = (version: string): number[] =>
  version.replace("≤", "").split(".").map(Number);

const atMost = (version: string, max: string): boolean => {
  const [a, b] = [parseVersion(version), parseVersion(max)];
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const diff = (a[i] ?? 0) - (b[i] ?? 0);
    if (diff !== 0) return diff < 0;
  }
  return true;
};

/**
 * The IDs of the web features that became Baseline after {@link BASELINE_YEAR}, or not
 * yet, that each minimum browser supports.
 */
export const NEWER_SUPPORTED_FEATURES = Object.entries(features)
  .filter(([, feature]) => {
    if (feature.kind !== "feature") return false;
    const { baseline_low_date: date, support } = feature.status;
    if (date != null && Number(date.replace("≤", "").slice(0, 4)) <= BASELINE_YEAR)
      return false;
    return MINIMUMS.every(([, browser, min]) => {
      const version = support[browser as keyof typeof support];
      return version != null && atMost(version, min);
    });
  })
  .map(([id]) => id);

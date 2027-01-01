// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { license } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";

const EDITIONS: Record<license.Edition, string> = { d: "Desktop", e: "Enterprise" };

export const editionLabel = ({ edition }: license.License): string => EDITIONS[edition];

/** The day a license expires, in UTC so every time zone shows the issued date. */
export const formatExpiry = (exp: number): string =>
  TimeStamp.seconds(exp)
    .date()
    .toLocaleDateString(undefined, { dateStyle: "medium", timeZone: "UTC" });

/** The license's term on one line: when it ends, or the versions it covers. */
export const describeTerm = ({ exp, maxVersion }: license.License): string => {
  const until = exp == null ? null : formatExpiry(exp);
  if (until == null && maxVersion == null) return "Perpetual";
  if (until == null) return `Perpetual, covers versions up to ${maxVersion}`;
  if (maxVersion == null) return `Expires ${until}`;
  return `Subscription until ${until}, then versions up to ${maxVersion}`;
};

/** Whether the license puts no cap on channels. */
export const channelsUnlimited = ({ channels }: license.License): boolean =>
  channels === 0;

export const describeChannels = (lic: license.License): string =>
  channelsUnlimited(lic) ? "Unlimited" : `Up to ${lic.channels}`;

/** Where a license runs: on any machine, on the host, or on another machine only. */
export type Binding = "floating" | "host" | "other";

/**
 * Judges where the license runs against the host's fingerprint. The fingerprint holds
 * scheme 1 hashes bare and the hashes of a later scheme after its number and a colon.
 */
export const resolveBinding = (
  { fingerprints, fingerprintScheme }: license.License,
  fingerprint: string[],
): Binding => {
  if (fingerprints.length === 0) return "floating";
  const prefix = fingerprintScheme === 1 ? "" : `${fingerprintScheme}:`;
  const host = new Set(fingerprint);
  return fingerprints.some((hash) => host.has(prefix + hash)) ? "host" : "other";
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { license as client } from "@synnaxlabs/client";

import type { schema } from "@/server/db";
import { bind } from "@/server/license/fingerprint";

export const CLAIMS_VERSION = 1;

const EDITION_CODES: Record<schema.Edition, client.Edition> = {
  desktop: "d",
  enterprise: "e",
};

export interface BuildArgs {
  license: schema.License;
  /** Machine fingerprints to bind the license key to. Empty for a floating key. */
  fingerprint: string[];
  /** scheme is the key's fingerprint scheme. Defaults to the one the fingerprint asks. */
  scheme?: number;
  now: Date;
}

const seconds = (date: Date): number => Math.floor(date.getTime() / 1000);

/** build assembles the claim set a Core verifies from a stored license. */
export const build = ({
  license,
  fingerprint,
  scheme: keyScheme,
  now,
}: BuildArgs): client.License => {
  const { scheme, hashes } = bind(fingerprint, keyScheme);
  return {
    jti: license.key,
    iat: seconds(now),
    exp: license.expiresAt == null ? undefined : seconds(license.expiresAt),
    claimsVersion: CLAIMS_VERSION,
    organization: license.organization,
    edition: EDITION_CODES[license.edition],
    fingerprints: hashes,
    fingerprintScheme: scheme,
    machines: license.nodes,
    channels: license.channels,
    maxVersion: license.maxVersion ?? undefined,
    required: [],
  };
};

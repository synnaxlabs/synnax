// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { certificate, secret, Synnax } from "@synnaxlabs/client";

/** The secrets and file certificates that a grant names. */
export interface GrantItems {
  secrets: secret.Key[];
  certificates: certificate.Key[];
}

/** The secrets and certificates that a device sends. An absent key is skipped. */
export interface GrantSources {
  secrets?: (secret.Key | null | undefined)[];
  certificates?: (certificate.Key | null | undefined)[];
}

/**
 * @returns the items that a grant names so that a rack can read the given secrets and
 * certificates. A file certificate is named as a certificate, and a stored certificate
 * by the secret that holds its private key.
 * @throws {Error} if a stored certificate has no private key.
 */
export const retrieveGrantItems = async (
  client: Synnax,
  { secrets = [], certificates = [] }: GrantSources,
): Promise<GrantItems> => {
  const items: GrantItems = {
    secrets: secrets.filter((k): k is secret.Key => k != null),
    certificates: [],
  };
  for (const key of certificates) {
    if (key == null) continue;
    const c = await client.certificates.retrieve(key);
    if (c.source === "file") items.certificates.push(c.key);
    else if (c.privateKey == null)
      throw new Error(`Certificate ${c.name} has no private key.`);
    else items.secrets.push(c.privateKey);
  }
  return items;
};

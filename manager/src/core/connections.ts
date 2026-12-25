// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";

import type { Snapshot } from "@/core/snapshot";

/** Who can connect to the Core, and how. */
export interface Connections {
  /** Whether other computers must use TLS. */
  encrypted: boolean;
  /** Whether a program on another computer can connect. */
  otherComputers: boolean;
}

/**
 * @returns undefined for a Core that does not run, and for one with several addresses,
 * which only its config file can change.
 */
export const readConnections = ({
  condition,
  state,
}: Snapshot): Connections | undefined => {
  if (condition !== "running" || state?.addresses.length !== 1) return undefined;
  const [{ secure, loopback }] = state.addresses;
  return { encrypted: secure, otherComputers: !loopback };
};

/**
 * @returns the certificate authority that other computers must trust, or undefined when
 * none can connect with TLS.
 */
export const readAuthority = ({
  condition,
  state,
}: Snapshot): installation.Authority | undefined => {
  if (condition !== "running") return undefined;
  const served = state?.addresses.some(({ secure, loopback }) => secure && !loopback);
  return served ? state?.ca : undefined;
};

// `synnax service status` has the same span and the same words.
const SOON = TimeSpan.days(60);

/** @returns what a person must do about a certificate that ends soon, or undefined. */
export const describeExpiry = (
  { expires }: installation.Authority,
  now: TimeStamp,
): string | undefined => {
  if (now.add(SOON).before(expires)) return undefined;
  const date = expires.toString("ISODate", "local");
  const ends = now.after(expires)
    ? `ended on ${date}, so no other computer can connect`
    : `ends on ${date}. After that, no other computer can connect`;
  return `The CA certificate ${ends}. To make a new one, stop the Core, delete ca.crt and ca.key in its certificate folder, and start it. Then trust the new certificate on each computer.`;
};

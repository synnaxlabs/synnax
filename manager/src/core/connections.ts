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

const formatDate = (time: TimeStamp): string => time.toString("ISODate", "local");

// `synnax service status` warns as early.
const SOON = TimeSpan.days(60);

const REPLACE = 'To replace it, see "Replace the CA" at docs.synnaxlabs.com.';

/**
 * @returns what is wrong at now with the dates of the certificate, and what a person
 * can do, or undefined while they are good.
 */
export const describeDates = (
  { starts, expires }: installation.Authority,
  now: TimeStamp,
): string | undefined => {
  if (now.before(starts))
    return `The date of this computer, ${formatDate(now)}, is before the certificate was made, so no other computer can connect. This computer still records data. Check its date and time.`;
  if (now.afterEq(expires))
    return `The certificate ended on ${formatDate(expires)}, so no other computer can connect. This computer still records data. ${REPLACE}`;
  if (now.add(SOON).afterEq(expires))
    return `The certificate ends on ${formatDate(expires)}, and then no other computer can connect. ${REPLACE}`;
  return undefined;
};

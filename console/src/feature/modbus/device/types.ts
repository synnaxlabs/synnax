// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack } from "@synnaxlabs/client";

export const MAKE = "Modbus";

/** The name a rack lists in its integrations when its Driver runs this one. */
export const INTEGRATION_KEY = rack.integrationZ.enum.modbus;

export type WriteCodes = "multiple" | "single";

export type Transport = "tcp" | "rtu";

/** The baud rates the Driver accepts, which libmodbus sets on every platform. */
export const BAUD_RATES = [
  1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200, 230400,
] as const;

export const PARITIES = ["none", "even", "odd"] as const;
export type Parity = (typeof PARITIES)[number];

export const STOP_BITS = [1, 2] as const;

/**
 * The order of the four bytes of a two-register value as the device sends them, with A
 * the most significant byte. A one-register value uses the first two letters.
 */
export const BYTE_ORDERS = ["ABCD", "BADC", "CDAB", "DCBA"] as const;
export type ByteOrder = (typeof BYTE_ORDERS)[number];

interface Swaps {
  swapBytes: boolean;
  swapWords: boolean;
}

// The Driver puts the low word first unless swapWords is set.
const SWAPS: Record<ByteOrder, Swaps> = {
  ABCD: { swapBytes: false, swapWords: true },
  BADC: { swapBytes: true, swapWords: true },
  CDAB: { swapBytes: false, swapWords: false },
  DCBA: { swapBytes: true, swapWords: false },
};

/** @returns the device swap settings that give the byte order. */
export const swapsOf = (order: ByteOrder): Swaps => SWAPS[order];

/** @returns the byte order that the device swap settings give. */
export const byteOrderOf = ({ swapBytes, swapWords }: Swaps): ByteOrder => {
  if (swapWords) return swapBytes ? "BADC" : "ABCD";
  return swapBytes ? "DCBA" : "CDAB";
};

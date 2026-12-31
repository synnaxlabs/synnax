// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const LONGEST_PORT = "port0/line31".length;

/** @returns whether an address is longer than a port, such as a node ID or a topic. */
export const isLongAddress = (address: string): boolean =>
  address.length > LONGEST_PORT;

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { url } from "@synnaxlabs/x";

import type { Session } from "@/session";

export interface Core extends Pick<Session.Core.Core, "host" | "port" | "insecure"> {}

/** @returns the URL of the browser Console that the Core serves. */
export const toURL = ({ host, port, insecure }: Core): string =>
  `${insecure ? "http" : "https"}://${url.formatAddress(host, port)}`;

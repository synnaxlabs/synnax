// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Core } from "@/session/core/slice";
import { Runtime } from "@/session/runtime";

/** The fields of a Core record that say how to reach it. */
export interface Reach extends Pick<Core, "host" | "port" | "insecure"> {
  cnsa2?: boolean;
}

/** What a client needs to reach a Core: its address, and the TLS proxy, if any. */
export interface ReachParams {
  host: string;
  port: number;
  insecure: boolean;
  tlsProxy?: string;
}

/**
 * Returns the TLS proxy that reaches a Core, or undefined to reach it directly. A CNSA
 * 2.0 Core is reached through the loopback proxy of the desktop Console, because no
 * webview offers ML-KEM-1024.
 */
export const tlsProxyOf = (cnsa2?: boolean): string | undefined =>
  cnsa2 === true ? Runtime.TLS_PROXY : undefined;

/** Returns what a client needs to reach the Core. */
export const reachParamsOf = ({ host, port, insecure, cnsa2 }: Reach): ReachParams => {
  const params: ReachParams = { host, port, insecure };
  const tlsProxy = tlsProxyOf(cnsa2);
  if (tlsProxy != null) params.tlsProxy = tlsProxy;
  return params;
};

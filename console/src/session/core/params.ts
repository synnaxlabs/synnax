// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection } from "@synnaxlabs/client";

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

/** The message of a CNSA 2.0 Core that the Console cannot reach without its proxy. */
export const PROXY_STOPPED_MESSAGE = "CNSA 2.0 proxy not running";

/**
 * Returns why the Console cannot reach a CNSA 2.0 Core, in full sentences, or undefined
 * when it can: the Core does not use CNSA 2.0, the proxy runs, or no proxy exists.
 */
export const proxyErrorOf = (cnsa2?: boolean): string | undefined => {
  const error = Runtime.TLS_PROXY_ERROR;
  if (cnsa2 !== true || Runtime.TLS_PROXY != null || error == null) return undefined;
  return (
    `The Console's CNSA 2.0 proxy did not start: ${error}. ` +
    "Restart the Console after you fix it."
  );
};

/**
 * Returns the status of a CNSA 2.0 Core that the Console cannot reach because its
 * proxy did not start, or undefined when {@link proxyErrorOf} finds no such reason.
 */
export const proxyStatusOf = (cnsa2?: boolean): connection.ErrorStatus | undefined => {
  const description = proxyErrorOf(cnsa2);
  if (description == null) return undefined;
  return {
    ...connection.DEFAULT_STATUS,
    variant: "error",
    message: PROXY_STOPPED_MESSAGE,
    description,
    details: { ...connection.DEFAULT_STATUS.details, reason: "unreachable" },
  };
};

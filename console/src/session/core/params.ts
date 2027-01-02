// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";

import type { Core } from "@/session/core/slice";
import { Runtime } from "@/session/runtime";

/** The fields of a Core record that say how to reach it. */
export interface Reach extends Pick<Core, "host" | "port" | "insecure" | "ca"> {
  cnsa2?: boolean;
}

/** The fields of a Core record that say which TLS proxy reaches it, if any. */
export type Trust = Pick<Reach, "cnsa2" | "ca">;

/** What a client needs to reach a Core: its address, and the TLS proxy, if any. */
export interface ReachParams {
  host: string;
  port: number;
  insecure: boolean;
  tlsProxy?: string;
}

const usesProxy = ({ cnsa2, ca }: Trust): boolean => cnsa2 === true || ca != null;

/**
 * Returns the TLS proxy that reaches a Core, or undefined to reach it directly. The
 * loopback proxy of the desktop Console reaches a CNSA 2.0 Core, because no webview
 * offers ML-KEM-1024, and a Core whose CA a person accepted, because no webview trusts
 * that CA. The path of the proxy names its mode, which picks the algorithms.
 */
export const tlsProxyOf = (trust: Trust = {}): string | undefined => {
  if (Runtime.TLS_PROXY == null || !usesProxy(trust)) return undefined;
  if (trust.cnsa2 === true) return `${Runtime.TLS_PROXY}/cnsa2`;
  return `${Runtime.TLS_PROXY}/ca=${trust.ca}`;
};

/** Returns what a client needs to reach the Core. */
export const reachParamsOf = ({
  host,
  port,
  insecure,
  ...trust
}: Reach): ReachParams => {
  const params: ReachParams = { host, port, insecure };
  const tlsProxy = tlsProxyOf(trust);
  if (tlsProxy != null) params.tlsProxy = tlsProxy;
  return params;
};

/** A part of a sentence. A code part names a path or a variable. */
export interface TextPart {
  text: string;
  code?: boolean;
}

const descriptionOf = (parts: TextPart[]): string =>
  parts.map(({ text, code }) => (code ? Status.inlineCode(text) : text)).join("");

const causeOf = (error?: string): string =>
  (error ?? "unknown error").replace(/\.$/, "");

const caFileParts = ({
  kind,
  path,
  variable,
  error,
}: Runtime.TLSProxyError): TextPart[] | undefined => {
  if (path == null || variable == null) return undefined;
  const file: TextPart[] = [
    { text: path, code: true },
    { text: ", which " },
    { text: variable, code: true },
    { text: " names," },
  ];
  switch (kind) {
    case "missing":
      return [{ text: "The CA file " }, ...file, { text: " does not exist." }];
    case "unreadable":
      return [
        { text: "The Console cannot read the CA file " },
        ...file.slice(0, -1),
        { text: ` names: ${causeOf(error)}.` },
      ];
    case "no_certificate":
      return [
        { text: "The CA file " },
        ...file,
        { text: " holds no PEM certificate." },
      ];
    default:
      return undefined;
  }
};

const fileParts = ({
  kind,
  step,
  path,
  error,
}: Runtime.TLSProxyError): TextPart[] | undefined => {
  if (kind !== "file" || step == null || path == null) return undefined;
  return [
    { text: `The Console cannot ${step} ` },
    { text: path, code: true },
    // a long path takes whole lines, so no punctuation follows it
    { text: ` because of this error: ${causeOf(error)}.` },
  ];
};

const proxyNameOf = ({ cnsa2 }: Trust): string =>
  cnsa2 === true ? "CNSA 2.0 proxy" : "TLS proxy";

const proxyReasonOf = (
  trust: Trust = {},
  error?: Runtime.TLSProxyError,
): TextPart[] | undefined => {
  if (!usesProxy(trust) || error == null) return undefined;
  const cause = caFileParts(error) ??
    fileParts(error) ?? [
      { text: `It failed with this error: ${causeOf(error.error)}.` },
    ];
  return [
    { text: `The Console's ${proxyNameOf(trust)} did not start. ` },
    ...cause,
    { text: " Restart the Console after you fix it." },
  ];
};

/**
 * Returns why the Console cannot reach a Core through its TLS proxy, in full sentences,
 * or undefined when it can: the Core needs no proxy, the proxy runs, or no proxy
 * exists. It renders again when the proxy fails to start.
 */
export const useProxyReason = (trust?: Trust): TextPart[] | undefined =>
  proxyReasonOf(trust, Runtime.useTLSProxyError());

/** Returns the message of the status of a Core whose TLS proxy did not start. */
export const proxyMessageOf = (trust: Trust = {}): string =>
  `${proxyNameOf(trust)} not running`;

/**
 * Returns the status of a Core that the Console cannot reach because its TLS proxy did
 * not start, or undefined when {@link useProxyReason} finds no such reason. The
 * description has each path and variable in backticks.
 */
export const proxyStatusOf = (
  trust: Trust = {},
  error: Runtime.TLSProxyError | undefined = Runtime.getTLSProxyError(),
): connection.ErrorStatus | undefined => {
  const reason = proxyReasonOf(trust, error);
  if (reason == null) return undefined;
  return {
    ...connection.DEFAULT_STATUS,
    variant: "error",
    message: proxyMessageOf(trust),
    description: descriptionOf(reason),
    details: { ...connection.DEFAULT_STATUS.details, reason: "unreachable" },
  };
};

/** Returns {@link proxyStatusOf}, and renders again when the proxy fails to start. */
export const useProxyStatus = (trust?: Trust): connection.ErrorStatus | undefined =>
  proxyStatusOf(trust, Runtime.useTLSProxyError());

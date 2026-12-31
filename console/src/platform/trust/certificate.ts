// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, UntrustedCertificate } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { strings, url } from "@synnaxlabs/x";
import { invoke } from "@tauri-apps/api/core";
import { useState } from "react";
import * as z from "zod";

import { Address } from "@/platform/address";
import { Session } from "@/session";

const certificateZ = z.discriminatedUnion("state", [
  z.object({ state: z.literal("trusted") }),
  z.object({ state: z.literal("unknown"), ca: z.string() }),
  z.object({ state: z.literal("changed") }),
  z.object({ state: z.literal("no_ca") }),
  z.object({ state: z.literal("expired") }),
  z.object({ state: z.literal("not_yet_valid") }),
  z.object({ state: z.literal("wrong_host") }),
  z.object({ state: z.literal("revoked") }),
  z.object({ state: z.literal("invalid"), error: z.string() }),
]);

/**
 * What the certificate of a Core means for a connection to it. The Console connects
 * only to a trusted one. An unknown one needs a person, who compares the code of its
 * CA. Each other state is a problem that no answer of a person in the Console solves.
 */
export type Certificate = z.infer<typeof certificateZ>;

type Target = Session.Core.Reach;

/**
 * Reports whether the desktop Console can read the certificate of a Core. A browser
 * checks a certificate itself, and the CNSA 2.0 proxy trusts one CA file. A Core on
 * another computer can have one although its record says no TLS: the person who added
 * the Core did not know. On this computer, a Core with one also serves without TLS.
 */
const isReadable = (core?: Target): core is Target =>
  core != null &&
  Session.Runtime.ENGINE === "tauri" &&
  core.cnsa2 !== true &&
  !(core.insecure && Address.isLoopback(core.host));

/**
 * Reports whether the certificate decides if this Console connects to the Core. Synnax
 * Desktop starts its own Core, so it needs no check of that one.
 */
const isChecked = (core?: Target): core is Target =>
  !Session.Runtime.CORE_EMBEDDED && isReadable(core);

/**
 * Reads what the certificate of any Core means for a connection to it, also in Synnax
 * Desktop. Undefined when the Console cannot read one, such as from a Core that is off.
 */
export const inspect = async (core?: Target): Promise<Certificate | undefined> => {
  if (!isReadable(core)) return undefined;
  const { host, port, ca } = core;
  try {
    const read = await invoke("core_certificate", { host, port, accepted: ca });
    return certificateZ.parse(read);
  } catch (error) {
    console.warn("Failed to read the certificate of the Core", error);
    return undefined;
  }
};

/**
 * Reads what the certificate of a Core that this Console connects to means for the
 * connection. Undefined when the Console cannot read one, such as from a Core that is
 * down: the status of the connection reports that.
 */
export const retrieve = async (core?: Target): Promise<Certificate | undefined> =>
  isChecked(core) ? await inspect(core) : undefined;

/** The state of a read of the certificate of a Core. */
export interface Read {
  /** Undefined while it loads, and when the Console cannot read one. */
  certificate?: Certificate;
  /** Whether a read is still going on. */
  pending: boolean;
  /** Reads the certificate again. */
  retry: () => void;
}

/**
 * Reads what the certificate of a Core means for a connection to it.
 * @param core - The Core.
 * @param enabled - Whether to read it. A false value reports no certificate.
 */
export const use = (core: Target | undefined, enabled: boolean = true): Read => {
  const [attempt, setAttempt] = useState(0);
  const key =
    enabled && isChecked(core)
      ? `${core.host}:${core.port}:${core.insecure}:${core.ca}`
      : null;
  const [read, setRead] = useState<{
    key: string;
    attempt: number;
    certificate?: Certificate;
  }>();
  useAsyncEffect(
    async (signal) => {
      if (key == null || signal.aborted) return;
      const certificate = await retrieve(core);
      if (!signal.aborted) setRead({ key, attempt, certificate });
    },
    [key, attempt],
  );
  const retry = (): void => setAttempt((a) => a + 1);
  if (key == null) return { pending: false, retry };
  if (read?.key !== key) return { pending: true, retry };
  return { certificate: read.certificate, pending: read.attempt !== attempt, retry };
};

const textOf = (
  core: Target,
  certificate: Certificate,
): Pick<connection.Status, "message" | "description"> => {
  const address = url.formatAddress(core.host, core.port);
  switch (certificate.state) {
    case "trusted":
      return {
        message: "The Core uses TLS",
        description:
          `The Core at ${address} encrypts its connections. Edit the connection and ` +
          "set its security to TLS.",
      };
    case "unknown":
      return {
        message: "Certificate not accepted yet",
        description:
          `The Console does not know the certificate of the Core at ${address}. ` +
          "Compare its certificate code when you log in.",
      };
    case "changed":
      return {
        message: "The certificate of the Core changed",
        description:
          `The Core at ${address} did not send the CA certificate that you accepted. ` +
          "Another computer may answer in its place, so the Console does not connect. " +
          "If someone gave the Core a new certificate, edit the connection, forget " +
          "the certificate, and compare the new code.",
      };
    case "no_ca":
      return {
        message: "The certificate of the Core is not trusted",
        description:
          `The Core at ${address} does not send its CA certificate, so there is no ` +
          "code to compare. Install the CA certificate of the Core on this computer: " +
          'see "Install certificates" at docs.synnaxlabs.com.',
      };
    case "expired":
      return {
        message: "The certificate of the Core ended",
        description:
          `The certificate of the Core at ${address} is too old. Give the Core a new ` +
          "certificate, or correct the date of this computer.",
      };
    case "not_yet_valid":
      return {
        message: "The certificate of the Core is not valid yet",
        description:
          "Correct the date and time of this computer and of the computer of the Core.",
      };
    case "wrong_host":
      return {
        message: "The certificate of the Core is for another address",
        description:
          `The certificate does not cover ${core.host}. Connect with the name or an ` +
          "address of the computer of the Core.",
      };
    case "revoked":
      return {
        message: "The certificate of the Core was withdrawn",
        description:
          `The issuer of the certificate of the Core at ${address} withdrew it. Give ` +
          "the Core a new certificate.",
      };
    case "invalid":
      return {
        message: "The certificate of the Core is not valid",
        description: strings.completeSentence(
          `The Console refused the certificate of the Core at ${address}: ${certificate.error}`,
        ),
      };
  }
};

/**
 * Returns the status of a Core that the Console does not connect to because of its
 * certificate, or undefined when the certificate is trusted or was not read. A Core
 * with a trusted certificate still gets one when its record says no TLS.
 */
export const statusOf = (
  core?: Target,
  certificate?: Certificate,
): connection.ErrorStatus | undefined => {
  if (core == null || certificate == null) return undefined;
  if (certificate.state === "trusted" && !core.insecure) return undefined;
  const text = textOf(core, certificate);
  return {
    ...connection.DEFAULT_STATUS,
    ...text,
    variant: "error",
    details: {
      ...connection.DEFAULT_STATUS.details,
      reason: "unreachable",
      error: new UntrustedCertificate(text.message),
    },
  };
};

/**
 * Explains a failed connection to a Core. A webview does not say that it refused a
 * certificate, so this reads the certificate after each failure.
 * @param core - The Core.
 * @param status - The status of the connection to the Core.
 * @returns The status that names the problem of the certificate, or undefined when the
 * connection works or fails for another reason.
 */
export const useStatus = (
  core: Target | undefined,
  status?: connection.Status | null,
): connection.ErrorStatus | undefined => {
  const failed = status?.variant === "error" && status.details.reason === "unreachable";
  const { certificate } = use(core, failed);
  return statusOf(core, certificate);
};

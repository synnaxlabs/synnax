// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, url } from "@synnaxlabs/x";
import * as z from "zod";

/** Base class for all freighter-specific errors */
export class FreighterError extends /* @__PURE__ */ errors.createTyped("freighter") {}

/** Error thrown when reaching the end of a file or stream */
export class EOF extends /* @__PURE__ */ FreighterError.sub("eof") {
  constructor() {
    super("EOF");
  }
}

/** Error thrown when attempting to operate on a closed stream */
export class StreamClosed extends /* @__PURE__ */ FreighterError.sub("stream_closed") {
  constructor() {
    super("StreamClosed");
  }
}

/**
 * Error thrown when the unread messages and unjoined message parts of a stream pass its
 * limit in bytes, or when a response is larger than the client reads into memory.
 */
export class ReceiveOverflow
  extends /* @__PURE__ */ FreighterError.sub("receive_overflow") {}

/**
 * Thrown when a target answers with an HTTP status that is not a success and carries no
 * error that the client decodes. status is the HTTP status, such as 502 from a proxy
 * that cannot reach the target. An HTTP 413 gives a {@link RequestTooLarge}.
 */
export class HTTPStatusError extends /* @__PURE__ */ FreighterError.sub("http_status") {
  readonly status: number;

  constructor(message: string, status: number, options?: ErrorOptions) {
    super(message, options);
    this.status = status;
  }
}

/**
 * Thrown when a request body is larger than its target takes: by the client before it
 * sends the request, with size and limit set, or for the target's HTTP 413, with
 * neither set. size is the size of the body in bytes, and limit the largest body in
 * bytes that the client sends.
 */
export class RequestTooLarge
  extends /* @__PURE__ */ FreighterError.sub("request_too_large")
{
  readonly size?: number;
  readonly limit?: number;

  constructor(
    message: string,
    { size, limit }: { size?: number; limit?: number } = {},
  ) {
    super(message);
    this.size = size;
    this.limit = limit;
  }
}

/** Thrown when a target sends no response within the timeout. */
export class Timeout extends /* @__PURE__ */ FreighterError.sub("timeout") {}

/**
 * Thrown when the target stops while it handles a request, or when a server that passes
 * the request on loses the target. The request may or may not have taken effect, so it
 * is not safe to resend it.
 */
export class Interrupted extends /* @__PURE__ */ FreighterError.sub("interrupted") {}

/** Arguments for constructing an Unreachable error */
export interface UnreachableParams {
  message?: string;
  url?: url.URL;
  /** Underlying error that caused the target to be unreachable (e.g. the original fetch
   * failure). Preserved on Error.cause for stack-trace continuity. */
  cause?: unknown;
  /**
   * False only when the failure proves that the target did not receive the request.
   * Defaults to true, so a resend could repeat it.
   */
  delivered?: boolean;
  /** A possible cause and what to do, which the message ends with. */
  hint?: string;
}

/** Thrown when a network target is unreachable. */
export class Unreachable extends /* @__PURE__ */ FreighterError.sub("unreachable") {
  url: url.URL;
  /**
   * False only when the failure proves that the target did not receive the request.
   * Defaults to true, so a resend could repeat it.
   */
  readonly delivered: boolean;
  /** A possible cause and what to do, which the message ends with. */
  readonly hint?: string;

  constructor(params: UnreachableParams = {}) {
    const {
      message = "Unreachable",
      url: endpoint = url.URL.UNKNOWN,
      cause,
      delivered = true,
      hint,
    } = params;
    super(
      hint == null ? message : `${message}. ${hint}`,
      cause !== undefined ? { cause } : undefined,
    );
    this.url = endpoint;
    this.delivered = delivered;
    this.hint = hint;
  }
}

/**
 * Why a runtime does not trust a certificate: it does not trust the issuer, the
 * certificate expired or is not valid yet, or it does not name the host of the target.
 */
export type CertificateProblem = "issuer" | "expired" | "not_yet_valid" | "hostname";

/** Options for constructing an UntrustedCertificate error. */
export interface UntrustedCertificateOptions extends ErrorOptions {
  problem?: CertificateProblem;
}

/** Thrown when the runtime does not trust the certificate of a target. */
export class UntrustedCertificate
  extends /* @__PURE__ */ FreighterError.sub("untrusted_certificate")
{
  /** Undefined when the runtime does not say, as in a browser. */
  readonly problem?: CertificateProblem;

  constructor(message?: string, options?: UntrustedCertificateOptions) {
    super(message, options);
    this.problem = options?.problem;
  }
}

/**
 * Thrown when the target refuses every TLS key exchange group that the runtime offers,
 * as a Core in cnsa2 mode does for a runtime without ML-KEM-1024.
 */
export class KeyExchangeRefused
  extends /* @__PURE__ */ FreighterError.sub("key_exchange_refused") {}

/** Thrown when a client that uses TLS reaches a target that does not. */
export class NoTLS extends /* @__PURE__ */ FreighterError.sub("no_tls") {}

/**
 * Thrown when a client without TLS reaches a target that uses TLS. Its cause is an
 * UntrustedCertificate when the runtime does not trust the certificate of the target.
 */
export class RequiresTLS extends /* @__PURE__ */ FreighterError.sub("requires_tls") {}

// Node and Bun give a code.
const CERTIFICATE_CODES = new Map<string, CertificateProblem>([
  ["CERT_UNTRUSTED", "issuer"],
  ["DEPTH_ZERO_SELF_SIGNED_CERT", "issuer"],
  ["SELF_SIGNED_CERT_IN_CHAIN", "issuer"],
  ["UNABLE_TO_GET_ISSUER_CERT", "issuer"],
  ["UNABLE_TO_GET_ISSUER_CERT_LOCALLY", "issuer"],
  ["UNABLE_TO_VERIFY_LEAF_SIGNATURE", "issuer"],
  ["CERT_HAS_EXPIRED", "expired"],
  ["CERT_NOT_YET_VALID", "not_yet_valid"],
  ["ERR_TLS_CERT_ALTNAME_INVALID", "hostname"],
]);
// Deno gives only a message.
const CERTIFICATE_MESSAGES: Array<[string, CertificateProblem]> = [
  ["invalid peer certificate: UnknownIssuer", "issuer"],
  ["invalid peer certificate: certificate expired", "expired"],
  ["invalid peer certificate: certificate not valid yet", "not_yet_valid"],
  ["invalid peer certificate: certificate not valid for name", "hostname"],
];
// OpenSSL codes for a TLS client that reads plain bytes as a TLS record. Node 22.22
// reports an HTTP/1.1 response as a record that is too long.
const NO_TLS_CODES = new Set([
  "ERR_SSL_WRONG_VERSION_NUMBER",
  "ERR_SSL_PACKET_LENGTH_TOO_LONG",
]);

// The handshake failure alert. OpenSSL 3.0 and 3.1 name it SSLV3, later releases
// SSL/TLS.
const HANDSHAKE_FAILURE_CODES = new Set([
  "ERR_SSL_SSLV3_ALERT_HANDSHAKE_FAILURE",
  "ERR_SSL_SSL/TLS_ALERT_HANDSHAKE_FAILURE",
]);

const causedBy = (err: unknown, matches: (err: object) => boolean): boolean => {
  if (typeof err !== "object" || err === null) return false;
  return matches(err) || ("cause" in err && causedBy(err.cause, matches));
};

// Returns the certificate problem that the error, or a cause of it, names.
const certificateProblem = (err: unknown): CertificateProblem | undefined => {
  if (typeof err !== "object" || err === null) return undefined;
  if ("code" in err && typeof err.code === "string") {
    const problem = CERTIFICATE_CODES.get(err.code);
    if (problem != null) return problem;
  }
  if ("message" in err && typeof err.message === "string") {
    const { message } = err;
    const match = CERTIFICATE_MESSAGES.find(([text]) => message.includes(text));
    if (match != null) return match[1];
  }
  return "cause" in err ? certificateProblem(err.cause) : undefined;
};

const describeProblem = (problem: CertificateProblem, host: string): string =>
  ({
    issuer: "is not trusted",
    expired: "has expired",
    not_yet_valid: "is not valid yet",
    hostname: `is not valid for ${host}`,
  })[problem];

const isNoTLS = (err: object): boolean =>
  "code" in err && typeof err.code === "string" && NO_TLS_CODES.has(err.code);

const isHandshakeFailure = (err: object): boolean =>
  "code" in err &&
  typeof err.code === "string" &&
  HANDSHAKE_FAILURE_CODES.has(err.code);

/**
 * @param proxied - True when a proxy can open the connection, so a certificate error
 * can be the proxy's.
 * @param missingGroups - Why the client offers none of the groups of a Core in cnsa2
 * mode, if it does not.
 * @returns an UntrustedCertificate for the target when the error, or a cause of it, is
 * a certificate that the runtime does not trust, a NoTLS when it is a target that does
 * not use TLS, or a KeyExchangeRefused when it is a refused handshake and missingGroups
 * is set. A certificate error for a target without TLS is a RequiresTLS caused by an
 * UntrustedCertificate, because only a redirect to HTTPS can cause it. Otherwise null.
 */
export const asTLSFailure = (
  err: unknown,
  target: url.URL,
  proxied: boolean = false,
  missingGroups?: string,
): UntrustedCertificate | NoTLS | RequiresTLS | KeyExchangeRefused | null => {
  const problem = certificateProblem(err);
  if (problem != null) {
    // A WebSocket does not follow redirects, so only an http target was redirected.
    // Through a proxy, the certificate can be the proxy's.
    const redirected = target.protocol === "http" && !proxied;
    const secure = redirected ? target.replace({ protocol: "https" }) : target;
    const untrusted = new UntrustedCertificate(
      `The certificate of ${secure.toString()} ${describeProblem(problem, target.host)}`,
      { cause: err, problem },
    );
    if (!redirected) return untrusted;
    return new RequiresTLS(`${target.toString()} uses TLS`, { cause: untrusted });
  }
  if (causedBy(err, isNoTLS))
    return new NoTLS(`${target.toString()} does not use TLS`, { cause: err });
  if (missingGroups != null && causedBy(err, isHandshakeFailure))
    return new KeyExchangeRefused(
      `${target.toString()} refused the TLS key exchange. The Core may accept only ` +
        `the CNSA 2.0 groups SecP384r1MLKEM1024 and MLKEM1024. ${missingGroups}`,
      { cause: err },
    );
  return null;
};

const httpStatusDataZ = z.object({ message: z.string(), status: z.number() });

const requestTooLargeDataZ = z.object({
  message: z.string(),
  size: z.number().optional(),
  limit: z.number().optional(),
});

const freighterErrorEncoder: errors.Encoder = (error: errors.Typed) => {
  if (!error.type.startsWith(FreighterError.TYPE)) return null;
  if (EOF.matches(error)) return { type: EOF.TYPE, data: "EOF" };
  if (StreamClosed.matches(error))
    return { type: StreamClosed.TYPE, data: "StreamClosed" };
  if (Unreachable.matches(error))
    return { type: Unreachable.TYPE, data: "Unreachable" };
  if (UntrustedCertificate.matches(error))
    return { type: UntrustedCertificate.TYPE, data: error.message };
  if (NoTLS.matches(error)) return { type: NoTLS.TYPE, data: error.message };
  if (KeyExchangeRefused.matches(error))
    return { type: KeyExchangeRefused.TYPE, data: error.message };
  if (RequiresTLS.matches(error))
    return { type: RequiresTLS.TYPE, data: error.message };
  if (ReceiveOverflow.matches(error))
    return { type: ReceiveOverflow.TYPE, data: error.message };
  if (Timeout.matches(error)) return { type: Timeout.TYPE, data: error.message };
  if (Interrupted.matches(error))
    return { type: Interrupted.TYPE, data: error.message };
  if (error instanceof HTTPStatusError)
    return {
      type: HTTPStatusError.TYPE,
      data: JSON.stringify({ message: error.message, status: error.status }),
    };
  if (error instanceof RequestTooLarge)
    return {
      type: RequestTooLarge.TYPE,
      data: JSON.stringify({
        message: error.message,
        size: error.size,
        limit: error.limit,
      }),
    };
  throw new Error(`Unknown error type: ${error.type}: ${error.message}`);
};

const freighterErrorDecoder: errors.Decoder = (encoded: errors.Payload) => {
  if (!encoded.type.startsWith(FreighterError.TYPE)) return null;
  switch (encoded.type) {
    case EOF.TYPE:
      return new EOF();
    case StreamClosed.TYPE:
      return new StreamClosed();
    case Unreachable.TYPE:
      return new Unreachable();
    case UntrustedCertificate.TYPE:
      return new UntrustedCertificate(encoded.data);
    case NoTLS.TYPE:
      return new NoTLS(encoded.data);
    case KeyExchangeRefused.TYPE:
      return new KeyExchangeRefused(encoded.data);
    case RequiresTLS.TYPE:
      return new RequiresTLS(encoded.data);
    case ReceiveOverflow.TYPE:
      return new ReceiveOverflow(encoded.data);
    case Timeout.TYPE:
      return new Timeout(encoded.data);
    case Interrupted.TYPE:
      return new Interrupted(encoded.data);
    case HTTPStatusError.TYPE: {
      const { message, status } = httpStatusDataZ.parse(JSON.parse(encoded.data));
      return new HTTPStatusError(message, status);
    }
    case RequestTooLarge.TYPE: {
      const { message, size, limit } = requestTooLargeDataZ.parse(
        JSON.parse(encoded.data),
      );
      return new RequestTooLarge(message, { size, limit });
    }
    default:
      throw new errors.Unknown(`Unknown error type: ${encoded.data}`);
  }
};

/** Registers the decoders of Freighter's errors, so each one survives the wire. */
export const registerErrors = (): void =>
  errors.register({ encode: freighterErrorEncoder, decode: freighterErrorDecoder });

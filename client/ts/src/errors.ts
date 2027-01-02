// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CertificateProblem,
  KeyExchangeRefused,
  type Middleware,
  NoTLS,
  RequestTooLarge,
  RequiresTLS,
  Timeout,
  Unreachable,
  UntrustedCertificate,
} from "@synnaxlabs/freighter";
import { array, errors, runtime, strings, url } from "@synnaxlabs/x";
import * as z from "zod";

export class SynnaxError extends /* @__PURE__ */ errors.createTyped("sy") {}

/** Raised when a validation error occurs. */
export class ValidationError extends /* @__PURE__ */ SynnaxError.sub("validation") {}

/**
 * Thrown when a request is larger than the Core takes: by the client before it sends
 * the request, or for an HTTP 413 from the Core or a proxy on the way.
 */
export class TooLargeError extends /* @__PURE__ */ ValidationError.sub("too_large") {}

/**
 * Thrown when an undo or a redo is too large to send. The change left its undo or redo
 * stack, so the next undo or redo goes to another change.
 */
export class ReversalTooLargeError
  extends /* @__PURE__ */ TooLargeError.sub("reversal")
{
  /**
   * Whether other changes to the same parts left the stack too, because they needed
   * this one reversed first.
   */
  readonly droppedOthers: boolean;
  /** Whether the stack still holds a change to undo or redo. */
  readonly othersLeft: boolean;

  constructor(cause: Error, droppedOthers: boolean, othersLeft: boolean) {
    super(cause.message, { cause });
    this.droppedOthers = droppedOthers;
    this.othersLeft = othersLeft;
  }

  static override matchExact(e: unknown): e is ReversalTooLargeError {
    return e instanceof Error && "type" in e && e.type === ReversalTooLargeError.TYPE;
  }
}

type Subject = "change" | "file" | "unit";

const tooLargeOf = (subject: Subject, { size, limit }: RequestTooLarge): string => {
  if (size == null || limit == null)
    return `the Core or a proxy on the way refused the ${subject} as too large`;
  if (subject === "change")
    return "the change is larger than the Core takes in one request";
  if (subject === "unit")
    return (
      `the files of the unit have ${size.toLocaleString("en-US")} bytes when ` +
      `compressed, and one request takes at most ${limit.toLocaleString("en-US")}`
    );
  return (
    `the file has ${size.toLocaleString("en-US")} bytes, and an import takes at most ` +
    `${limit.toLocaleString("en-US")}`
  );
};

/**
 * Turns the refusal of a request because of its size into a {@link TooLargeError}.
 * @returns any other error as it is.
 */
export const asTooLarge = (e: unknown, subject: Subject): Error =>
  e instanceof RequestTooLarge
    ? new TooLargeError(tooLargeOf(subject, e), { cause: e })
    : errors.fromUnknown(e);

/**
 * Throws a {@link TooLargeError} if the client, the Core or a proxy refuses the
 * request because of its size.
 */
export const sizeChecked = async <T>(
  send: () => Promise<T>,
  subject: Subject,
): Promise<T> => {
  try {
    return await send();
  } catch (e) {
    throw asTooLarge(e, subject);
  }
};

/** What the Core sent around a {@link PathError}. */
export interface PathErrorContext {
  /** The text before the path, such as the name of a file. */
  prefix?: string;
  /** The other errors that the Core sent with this one. */
  others?: Error[];
}

export class PathError extends /* @__PURE__ */ ValidationError.sub("path") {
  readonly path: string[];
  readonly error: Error;
  /** The text before the path, such as the name of a file, or an empty string. */
  readonly prefix: string;
  /** The other errors that the Core sent with this one, each a line of the message. */
  readonly others: Error[];
  static readonly encodedSchema = z.object({
    path: z.string().array(),
    error: errors.payloadZ,
    prefix: z.string().optional(),
    others: errors.payloadZ.array().optional(),
  });

  constructor(
    path: string | string[],
    error: Error,
    { prefix = "", others = [] }: PathErrorContext = {},
  ) {
    const arrPath = array.toArray(path);
    const message = `${arrPath.join(".")}: ${error.message}`;
    super(
      [
        prefix.length > 0 ? `${prefix}: ${message}` : message,
        ...others.map((e) => e.message),
      ].join("\n"),
    );
    this.path = arrPath.flatMap((p) => p.split("."));
    this.error = error;
    this.prefix = prefix;
    this.others = others;
  }

  static decode(payload: errors.Payload): PathError {
    const { path, error, prefix, others } = PathError.encodedSchema.parse(
      JSON.parse(payload.data),
    );
    return new PathError(path, errors.decode(error) as Error, {
      prefix,
      others: others?.map((e) => errors.decode(e) as Error),
    });
  }

  static override matchExact(e: unknown): e is PathError {
    return (
      e != null &&
      typeof e === "object" &&
      "path" in e &&
      "error" in e &&
      "type" in e &&
      typeof e.type === "string" &&
      e.type === PathError.TYPE
    );
  }
}

/** Raised when a user already has an account of a provider linked. */
export class ProviderLinkedError
  extends /* @__PURE__ */ ValidationError.sub("provider_linked") {}

/** Raised when a provider account is linked to another user. */
export class AccountLinkedError
  extends /* @__PURE__ */ ValidationError.sub("account_linked") {}

/**
 * Raised by a commit of a file that both the Core and Git changed after the last commit
 * of its unit. A pull shows both changes.
 */
export class PullFirstError extends /* @__PURE__ */ ValidationError.sub("pull_first") {}

/**
 * Raised by a write that leaves a link from one project to another, or from a global
 * record to a record of a project. Its message names each link.
 */
export class CrossedLinkError
  extends /* @__PURE__ */ ValidationError.sub("crossed_link") {}

/** Raised by a write that leaves a link from a global record to one of a project. */
export class GlobalLinkError extends /* @__PURE__ */ CrossedLinkError.sub("global") {}

/**
 * Raised by an apply whose plan changed after the caller planned it. `impact.planOf`
 * parses the plan as it is now.
 */
export class PlanChangedError
  extends /* @__PURE__ */ SynnaxError.sub("impact.plan_changed")
{
  /** plan is the plan as it is now, as the Core sent it. */
  readonly plan: string;

  constructor(plan: string) {
    super("the records that the change touches changed");
    this.plan = plan;
  }
}

/**
 * Raised when the Sift scan task of a rack refuses an upload. Its message holds the
 * heading and the reason of the reply, as the Python client's error does.
 */
export class UploadRejectedError
  extends /* @__PURE__ */ SynnaxError.sub("sift.upload_rejected")
{
  /** heading is the message of the reply, such as "Failed to upload to Sift". */
  readonly heading: string;
  /** description says why the scan task refused the upload. */
  readonly description: string;
  static readonly encodedSchema = z.object({
    message: z.string(),
    description: z.string(),
  });

  constructor(heading: string, description: string = "") {
    super(description === "" ? heading : `${heading}: ${description}`);
    this.heading = heading;
    this.description = description;
  }

  /** @returns the heading and the reason of the reply as separate fields. */
  toStatus(): { message: string; description: string } {
    return { message: this.heading, description: this.description };
  }
}

/** Raised by a keyed create while an earlier create with the same key still runs. */
export class InProgressError extends SynnaxError.sub("idempotency.in_progress") {}

/**
 * Raised by a write that only stores samples while the disk of the Core is full. Write
 * the samples again later. A writer that also streams goes on, and its `commitResult`
 * says that samples were not saved.
 */
export class DiskFullError extends SynnaxError.sub("storage.full") {}

/** AuthError is raised when an authentication error occurs. */
export class AuthError extends /* @__PURE__ */ SynnaxError.sub("auth") {}

/** Raised when the Core matches no user to a username and password. */
export class InvalidCredentialsError
  extends /* @__PURE__ */ AuthError.sub("invalid-credentials") {}

/** Raised when an OpenID Connect provider refuses the code of a login. */
export class ProviderRefusedError
  extends /* @__PURE__ */ AuthError.sub("provider_refused") {}

/** Raised when no user is linked to the provider account of a login. */
export class AccountUnlinkedError
  extends /* @__PURE__ */ AuthError.sub("account_unlinked") {}

/** Raised when a right proof belongs to a user that an administrator disabled. */
export class UserDisabledError extends /* @__PURE__ */ AuthError.sub("user_disabled") {}

/** Raised when another user already holds a username. */
export class RepeatedUsernameError extends AuthError.sub("repeated-username") {}

/** Raised when a user that already has a password is given a first one. */
export class PasswordExistsError extends AuthError.sub("password_exists") {}

/** Raised when a request or login has no credentials, API key, token, or cookie. */
export class MissingCredentialsError
  extends /* @__PURE__ */ AuthError.sub("missing_credentials") {}

/** Raised when the client cannot load an API key, such as from Synnax Desktop. */
export class APIKeyUnavailableError
  extends /* @__PURE__ */ AuthError.sub("api_key_unavailable") {}

/** InvalidTokenError is raised when an authentication token is invalid. */
export class InvalidTokenError extends /* @__PURE__ */ AuthError.sub("invalid_token") {}

/**
 * Raised when a person ended the session. A client with a username and password does
 * not log in again by itself.
 */
export class SessionRevokedError
  extends /* @__PURE__ */ InvalidTokenError.sub("session_revoked") {}

/**
 * Raised when the session ended because the password that opened it changed. A client
 * with a username and password does not log in again by itself.
 */
export class PasswordChangedError
  extends /* @__PURE__ */ InvalidTokenError.sub("password_changed") {}

export class ExpiredTokenError extends /* @__PURE__ */ AuthError.sub("expired_token") {}

/** SessionEndedError is raised when the session a stream or request used has ended. */
export class SessionEndedError extends /* @__PURE__ */ AuthError.sub("session_ended") {}

/**
 * Raised when the Core runs too many password checks at once to check another. The
 * credentials are not rejected, so the caller can try again later.
 */
export class BusyError extends /* @__PURE__ */ AuthError.sub("busy") {}

/** Raised when the caller's policies do not permit the action. */
export class AccessDeniedError extends /* @__PURE__ */ AuthError.sub("access_denied") {
  toStatus() {
    return {
      message: "You do not have permission to do that",
      description: strings.startSentence(this.message),
    };
  }
}

/** UnexpectedError is raised when an unexpected error occurs. */
export class UnexpectedError extends /* @__PURE__ */ SynnaxError.sub("unexpected") {
  constructor(message: string) {
    super(`
    Unexpected error encountered:

    ${message}

    Please report this to the Synnax team.
    `);
  }
}

/** QueryError is raised when a query error occurs. */
export class QueryError extends /* @__PURE__ */ SynnaxError.sub("query") {}

export class NotFoundError extends /* @__PURE__ */ QueryError.sub("not_found") {}

export class MultipleFoundError
  extends /* @__PURE__ */ QueryError.sub("multiple_results") {}

/** UnsupportedError is raised when a query targets an entity that cannot answer it. */
export class UnsupportedError extends /* @__PURE__ */ QueryError.sub("unsupported") {}

/** RouteError is raised when a routing error occurs. */
export class RouteError extends /* @__PURE__ */ SynnaxError.sub("route") {
  path: string;

  constructor(message: string, path: string) {
    super(message);
    this.path = path;
  }
}

export class ControlError extends /* @__PURE__ */ SynnaxError.sub("control") {}

export class UnauthorizedError
  extends /* @__PURE__ */ ControlError.sub("unauthorized") {}

export class DisconnectedError extends /* @__PURE__ */ SynnaxError.sub("disconnected") {
  constructor(
    message: string = "Operation failed because no Core is connected.",
    options?: ErrorOptions,
  ) {
    super(message, options);
  }
}

/** Whether the error means the TLS setting or certificate of the Core does not fit. */
export const isTLSError = (err: unknown): boolean =>
  NoTLS.matches(err) ||
  RequiresTLS.matches(err) ||
  KeyExchangeRefused.matches(err) ||
  UntrustedCertificate.matches(err);

/**
 * Whether the error means the Core could not be reached: a request that failed on the
 * wire, failed on the TLS setting or certificate of the Core, or got no response in
 * time, or one short-circuited while the connection is known unreachable.
 */
export const isConnectionError = (err: unknown): boolean =>
  Unreachable.matches(err) ||
  isTLSError(err) ||
  Timeout.matches(err) ||
  DisconnectedError.matches(err);

// The status text of each kind of InternalError: what failed, then what the user loses
// and what to do now.
const INTERNAL_STATUSES = {
  connectionCheck: {
    message: "Stopped checking the connection to the Core",
    description:
      "The connection status no longer updates, and a lost connection does not " +
      "recover on its own. Reload the window to check again.",
  },
  previousCore: {
    message: "Failed to clear data from the previous Core",
    description:
      "A different Core now runs at this address, so some values may come from the " +
      "old one. Reload the window to clear them.",
  },
  liveUpdates: {
    message: "Failed to start live updates",
    description:
      "Lists and values do not update until live updates start. The connection " +
      "check tries again on its own.",
  },
  cacheRefresh: {
    message: "Failed to refresh cached data",
    description:
      "Some lists and values may be out of date until they change again. Reload " +
      "the window to fetch them again.",
  },
} as const;

const refreshesOnItsOwn = (records: string) =>
  `Views of ${records} refresh from the Core on their own. No action is needed.`;

// The status text of each kind of InternalError that one kind of record loses, such as
// "ranges".
const RECORD_STATUSES = {
  notify: {
    message: "Failed to show a change",
    description: (records: string) =>
      `Views of ${records} may not show the latest data. Reload the window to ` +
      "refresh them.",
  },
  viewRefresh: {
    message: "Failed to keep a view current",
    description: (records: string) =>
      `Views of ${records} may show old data until it changes again. Reload the ` +
      "window to fetch it again.",
  },
  recordLoad: {
    message: "Failed to load some records",
    description: (records: string) =>
      `Views of ${records} may leave out records that they should show. Reload the ` +
      "window to fetch them again.",
  },
  documentChange: {
    message: "Failed to apply a change",
    description: refreshesOnItsOwn,
  },
  remoteChange: {
    message: "Failed to apply a change from another session",
    description: refreshesOnItsOwn,
  },
  documentFetch: {
    message: "Failed to fetch the latest version",
    description: (records: string) =>
      `Views of ${records} may be out of date until they change again. Reload the ` +
      "window to fetch them again.",
  },
} as const;

/** The options of an InternalError that one kind of record loses. */
interface RecordErrorOptions extends ErrorOptions {
  /** The records, in the plural words the Console uses, such as "ranges". */
  records: string;
}

type InternalKind = keyof typeof INTERNAL_STATUSES;
type RecordKind = keyof typeof RECORD_STATUSES;

const isRecordKind = (kind: InternalKind | RecordKind): kind is RecordKind =>
  kind in RECORD_STATUSES;

/**
 * Raised for a failure of work that the client runs on its own, with no caller to
 * return it to, such as keeping its caches current. Its message names what failed, its
 * description says what the user loses and what to do, and its cause is the raw error.
 */
export class InternalError extends /* @__PURE__ */ SynnaxError.sub("internal") {
  readonly description: string;
  /** The kind of record that the failure belongs to, such as "Ranges". */
  readonly subject?: string;

  /**
   * @param kind - What failed.
   * @param options - The raw error as the cause, and for a kind that one kind of record
   * loses, the records in the plural words the Console uses, such as "ranges".
   */
  constructor(kind: RecordKind, options: RecordErrorOptions);
  constructor(kind: InternalKind, options: ErrorOptions);
  constructor(kind: InternalKind | RecordKind, options: ErrorOptions) {
    super(
      isRecordKind(kind)
        ? RECORD_STATUSES[kind].message
        : INTERNAL_STATUSES[kind].message,
      {
        cause: options.cause,
      },
    );
    if (isRecordKind(kind)) {
      const { records } = options as RecordErrorOptions;
      this.description = RECORD_STATUSES[kind].description(records);
      this.subject = strings.capitalize(records);
    } else this.description = INTERNAL_STATUSES[kind].description;
  }

  static override matchExact(e: unknown): e is InternalError {
    return super.matchExact(e) && "description" in e;
  }
}

/** Raised when an edit targets a document that is not in the client's cache. */
export class NotCachedError extends /* @__PURE__ */ SynnaxError.sub("not_cached") {}

/** Raised when the client is constructed in a runtime that it does not support. */
export class UnsupportedRuntimeError
  extends /* @__PURE__ */ SynnaxError.sub("unsupported_runtime") {}

/** Raised when time-series data is not contiguous. */
export class ContiguityError extends /* @__PURE__ */ SynnaxError.sub("contiguity") {}

/** Raised when the Core refuses a request over its license. */
export class LicenseError extends /* @__PURE__ */ SynnaxError.sub("license") {}

/** Raised when no license is active on the Core. */
export class MissingLicenseError extends /* @__PURE__ */ LicenseError.sub("missing") {}

/** Raised when the license on the Core no longer applies. */
export class ExpiredLicenseError extends /* @__PURE__ */ LicenseError.sub("expired") {}

/** Raised when a license key cannot be verified or is malformed. */
export class InvalidLicenseError extends /* @__PURE__ */ LicenseError.sub("invalid") {}

/** Raised when a license is bound to a different machine. */
export class LicenseFingerprintError
  extends /* @__PURE__ */ LicenseError.sub("fingerprint") {}

/** Raised when a channel would exceed the license's channel cap. */
export class LicenseLimitError extends /* @__PURE__ */ LicenseError.sub("too_many") {}

const belongsTo = (type: string, family: string): boolean =>
  type === family || type.startsWith(`${family}.`);

/** Whether a dispatch error from the Core means its transaction rolled back. */
export const isRefusal = (error: Error): boolean =>
  "type" in error &&
  typeof error.type === "string" &&
  errors.isTyped(error) &&
  (belongsTo(error.type, ValidationError.TYPE) ||
    belongsTo(error.type, QueryError.TYPE) ||
    belongsTo(error.type, AccessDeniedError.TYPE));

const decode = (payload: errors.Payload): Error | null => {
  if (!payload.type.startsWith(SynnaxError.TYPE)) return null;
  if (belongsTo(payload.type, ValidationError.TYPE)) {
    if (payload.type === PathError.TYPE) return PathError.decode(payload);
    if (payload.type === TooLargeError.TYPE) return new TooLargeError(payload.data);
    if (payload.type === ProviderLinkedError.TYPE)
      return new ProviderLinkedError(payload.data);
    if (payload.type === AccountLinkedError.TYPE)
      return new AccountLinkedError(payload.data);
    if (payload.type === PullFirstError.TYPE) return new PullFirstError(payload.data);
    if (payload.type === GlobalLinkError.TYPE) return new GlobalLinkError(payload.data);
    if (payload.type === CrossedLinkError.TYPE)
      return new CrossedLinkError(payload.data);
    return new ValidationError(payload.data);
  }

  if (payload.type.startsWith(AuthError.TYPE)) {
    if (payload.type.startsWith(InvalidCredentialsError.TYPE))
      return new InvalidCredentialsError(payload.data);
    if (payload.type === ProviderRefusedError.TYPE)
      return new ProviderRefusedError(payload.data);
    if (payload.type === AccountUnlinkedError.TYPE)
      return new AccountUnlinkedError(payload.data);
    if (payload.type === UserDisabledError.TYPE)
      return new UserDisabledError(payload.data);
    if (payload.type.startsWith(RepeatedUsernameError.TYPE))
      return new RepeatedUsernameError(payload.data);
    if (payload.type.startsWith(PasswordExistsError.TYPE))
      return new PasswordExistsError(payload.data);
    if (payload.type.startsWith(MissingCredentialsError.TYPE))
      return new MissingCredentialsError(payload.data);
    if (payload.type.startsWith(APIKeyUnavailableError.TYPE))
      return new APIKeyUnavailableError(payload.data);
    if (payload.type.startsWith(SessionRevokedError.TYPE))
      return new SessionRevokedError(payload.data);
    if (payload.type.startsWith(PasswordChangedError.TYPE))
      return new PasswordChangedError(payload.data);
    if (payload.type.startsWith(InvalidTokenError.TYPE))
      return new InvalidTokenError(payload.data);
    if (payload.type.startsWith(ExpiredTokenError.TYPE))
      return new ExpiredTokenError(payload.data);
    if (payload.type.startsWith(SessionEndedError.TYPE))
      return new SessionEndedError(payload.data);
    if (belongsTo(payload.type, AccessDeniedError.TYPE))
      return new AccessDeniedError(payload.data);
    if (payload.type.startsWith(BusyError.TYPE)) return new BusyError(payload.data);
    return new AuthError(payload.data);
  }

  if (payload.type.startsWith(UnexpectedError.TYPE))
    return new UnexpectedError(payload.data);

  if (belongsTo(payload.type, QueryError.TYPE)) {
    if (belongsTo(payload.type, NotFoundError.TYPE))
      return new NotFoundError(payload.data);
    if (belongsTo(payload.type, MultipleFoundError.TYPE))
      return new MultipleFoundError(payload.data);
    if (belongsTo(payload.type, UnsupportedError.TYPE))
      return new UnsupportedError(payload.data);
    return new QueryError(payload.data);
  }

  if (payload.type.startsWith(ControlError.TYPE)) {
    if (payload.type.startsWith(UnauthorizedError.TYPE))
      return new UnauthorizedError(payload.data);
    return new ControlError(payload.data);
  }

  if (payload.type === PlanChangedError.TYPE) return new PlanChangedError(payload.data);
  if (payload.type === UploadRejectedError.TYPE) {
    const { message, description } = UploadRejectedError.encodedSchema.parse(
      JSON.parse(payload.data),
    );
    return new UploadRejectedError(message, description);
  }
  if (payload.type === InProgressError.TYPE) return new InProgressError(payload.data);
  if (payload.type === DiskFullError.TYPE) return new DiskFullError(payload.data);
  if (payload.type.startsWith(NotCachedError.TYPE))
    return new NotCachedError(payload.data);

  if (payload.type.startsWith(RouteError.TYPE))
    return new RouteError(payload.data, payload.data);

  if (payload.type.startsWith(LicenseError.TYPE)) {
    if (payload.type.startsWith(MissingLicenseError.TYPE))
      return new MissingLicenseError(payload.data);
    if (payload.type.startsWith(ExpiredLicenseError.TYPE))
      return new ExpiredLicenseError(payload.data);
    if (payload.type.startsWith(InvalidLicenseError.TYPE))
      return new InvalidLicenseError(payload.data);
    if (payload.type.startsWith(LicenseFingerprintError.TYPE))
      return new LicenseFingerprintError(payload.data);
    if (payload.type.startsWith(LicenseLimitError.TYPE))
      return new LicenseLimitError(payload.data);
    return new LicenseError(payload.data);
  }

  return new UnexpectedError(payload.data);
};

const encode: errors.Encoder = (error) => {
  if (!error.type.startsWith(SynnaxError.TYPE)) return null;
  if (PathError.matchExact(error)) {
    const { path, error: cause, prefix, others } = error;
    return {
      type: PathError.TYPE,
      data: JSON.stringify({
        path,
        error: errors.encode(cause),
        prefix: prefix.length > 0 ? prefix : undefined,
        others: others.length > 0 ? others.map((e) => errors.encode(e)) : undefined,
      }),
    };
  }
  if (error instanceof PlanChangedError)
    return { type: PlanChangedError.TYPE, data: error.plan };
  if (error instanceof UploadRejectedError)
    return { type: UploadRejectedError.TYPE, data: JSON.stringify(error.toStatus()) };
  return { type: error.type, data: error.message };
};

/** Registers the decoders of the Core's errors, so each one survives the wire. */
export const registerErrors = (): void => errors.register({ encode, decode });

const CERTIFICATE_DOCS =
  "https://docs.synnaxlabs.com/reference/enterprise/certificates#install-the-certificate";

// Says what is wrong with a certificate that a new CA does not fix, and what to do.
const CERTIFICATE_FIXES: Record<
  Exclude<CertificateProblem, "issuer">,
  (host: string) => string
> = {
  expired: () => "has expired. Renew it, or correct the clock of this computer.",
  not_yet_valid: () =>
    "is not valid yet. Correct the clock of this computer or of the Core.",
  hostname: (host) =>
    `is not valid for ${host}. Connect to a host that the certificate names, or give ` +
    `the Core a certificate for ${host}.`,
};

const certificateFix = (err: unknown, host: string): string | undefined =>
  err instanceof UntrustedCertificate && err.problem != null && err.problem !== "issuer"
    ? CERTIFICATE_FIXES[err.problem](host)
    : undefined;

/**
 * @returns a middleware that decodes the errors of a transport to the Core at address,
 * and says in each connection error what the user can do about it.
 */
export const createErrorsMiddleware =
  (address: url.URL): Middleware =>
  async (ctx, next) => {
    try {
      return await next(ctx);
    } catch (err) {
      if (err instanceof Unreachable) {
        const message = `Cannot reach Core at ${url.formatAddress(err.url.host, err.url.port)}`;
        err.message = err.hint == null ? message : `${message}. ${err.hint}`;
      }
      const core = url.formatAddress(address.host, address.port);
      // A browser has no insecure or caCert setting to name.
      const browser = !runtime.usesNodeNetwork();
      const trust = "Set caCert or SYNNAX_CLIENT_CA_CERT";
      // A request can carry the error of a nested request, such as a login.
      if (err instanceof NoTLS && !(err.cause instanceof NoTLS)) {
        const fix = browser
          ? "Connect without TLS."
          : "If it runs with --insecure, set insecure: true or " +
            "SYNNAX_CLIENT_INSECURE=true.";
        throw new NoTLS(`The Core at ${core} does not use TLS. ${fix}`, { cause: err });
      }
      if (err instanceof RequiresTLS && !(err.cause instanceof RequiresTLS)) {
        const untrusted = UntrustedCertificate.matches(err.cause);
        let text = `The Core at ${core} uses TLS.`;
        if (browser && untrusted)
          text =
            `The Core at ${core} uses TLS, but this computer does not trust its ` +
            "certificate. Install the Core's CA certificate, then connect with TLS. " +
            `See ${CERTIFICATE_DOCS}.`;
        else if (browser) text += " Connect with TLS.";
        else {
          text += " Set insecure: false or SYNNAX_CLIENT_INSECURE=false.";
          const fix = certificateFix(err.cause, address.host);
          if (fix != null) text += ` Its certificate ${fix}`;
          else if (untrusted) text += ` ${trust} to the CA certificate that signed it.`;
        }
        throw new RequiresTLS(text, { cause: err });
      }
      if (
        err instanceof UntrustedCertificate &&
        !(err.cause instanceof UntrustedCertificate)
      ) {
        const fix = certificateFix(err, address.host);
        let text: string;
        if (fix != null) text = `The certificate of the Core at ${core} ${fix}`;
        else if (browser)
          text =
            `This computer does not trust the certificate of the Core at ${core}. ` +
            `Install the Core's CA certificate. See ${CERTIFICATE_DOCS}.`;
        else
          text =
            `The certificate of the Core at ${core} is not trusted. ${trust} to the ` +
            "CA certificate that signed it.";
        throw new UntrustedCertificate(text, { cause: err, problem: err.problem });
      }
      throw errors.fromUnknown(err);
    }
  };

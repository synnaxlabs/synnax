// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, id, strings, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import {
  type Config,
  DEFAULT_STATUS,
  DEFAULT_STATUS_DETAILS,
  type ErrorStatus,
  type Info,
  type NonErrorStatus,
  type Reason,
  type Status,
  type StatusDetails,
} from "@/connection/status";
import { version } from "@/connection/version";
import {
  AuthError,
  BusyError,
  ExpiredLicenseError,
  LinkReleaseError,
  MissingCredentialsError,
  MissingLicenseError,
} from "@/errors";
import { license } from "@/license";
import type { status } from "@/status";

/**
 * Everything that can move the connection status. The client is the only
 * producer: check and retry events come from its own loop, the rest arrive as
 * outside facts through its notify inbox.
 */
export type Event =
  | { type: "check.started" }
  /** The check ended with a result aimed at an earlier state. */
  | { type: "check.discarded" }
  | { type: "check.success"; info: Info }
  /** `info` comes from a check without auth, when one answered. */
  | { type: "check.failure"; error: Error; attempt: number; info?: Info }
  | { type: "stream.live" }
  | { type: "stream.drop"; error?: Error }
  | { type: "stream.denied"; error?: Error }
  | { type: "auth.success"; session: string }
  | { type: "auth.failure"; error: Error }
  | { type: "epoch.advanced"; epoch: number }
  | { type: "retry.scheduled"; attempt: number; nextAt: TimeStamp }
  | { type: "retry.exhausted" }
  | { type: "retry.requested" }
  | { type: "credentials.replaced" }
  | { type: "closed" };

const CONNECTED = "Connected";
const CONNECTING = "Connecting";
const RECONNECTING = "Reconnecting";
const UNREACHABLE = "Cannot reach Core";
const BUSY = "Core is busy";
const BUSY_DESCRIPTION =
  "The Core is checking too many passwords at the same time. The client keeps " +
  "trying, and it connects when the Core has a free slot.";
const INCOMPATIBLE = "Core version not supported";
const AUTH_FAILED = "Failed to authenticate";
const STREAM_DENIED = "No live updates";
const STREAM_DENIED_DESCRIPTION =
  "This user cannot receive live updates, so lists and statuses do not change on " +
  "their own. Reload the window to see the latest data, and ask an Owner for " +
  "access to live updates.";

const licenseError = (state: Exclude<license.State, "ok">): Error =>
  state === "missing"
    ? new MissingLicenseError(license.STATE_MESSAGES.missing)
    : new ExpiredLicenseError(license.STATE_MESSAGES.expired);

/** The status a freshly constructed client starts in. */
export const createInitialStatus = (config: Config): Status => ({
  ...DEFAULT_STATUS,
  key: id.create(),
  name: config.name ?? DEFAULT_STATUS.name,
  time: TimeStamp.now(),
  variant: "loading",
  message: CONNECTING,
  details: { ...DEFAULT_STATUS_DETAILS, clientVersion: config.clientVersion },
});

// Merges facts without touching variant or reason, so the union member holds.
const update = <S extends Status>(prev: S, details: Partial<StatusDetails>): S => ({
  ...prev,
  details: { ...prev.details, ...details },
});

/** Moves to a non-error variant, structurally dropping any parked reason. */
const enter = (
  prev: Status,
  variant: Exclude<status.Variant, "error">,
  message: string,
  details: Partial<StatusDetails> = {},
  description: string = "",
): NonErrorStatus => {
  const { reason: _, ...merged }: StatusDetails & { reason?: Reason } = {
    ...prev.details,
    ...details,
  };
  return { ...prev, variant, message, description, details: merged };
};

type ErrorCause =
  { reason: "unlicensed"; error: Error } | { reason: Exclude<Reason, "unlicensed"> };

const enterError = (
  prev: Status,
  message: string,
  details: Partial<StatusDetails> & ErrorCause,
  description: string = "",
): ErrorStatus => ({
  ...prev,
  variant: "error",
  message,
  description: strings.startSentence(description),
  details: { ...prev.details, ...details },
});

// The title follows the latest error, so it changes when a busy Core goes down or an
// unreachable one comes back busy.
const enterUnreachable = (
  prev: Status,
  details: Partial<StatusDetails> = {},
): ErrorStatus => {
  const error = details.error ?? prev.details.error;
  const cause = { ...details, reason: "unreachable" as const };
  if (BusyError.matches(error)) return enterError(prev, BUSY, cause, BUSY_DESCRIPTION);
  return enterError(prev, UNREACHABLE, cause, error?.message);
};

export const isSelfHealing = (reason: Reason): boolean => reason !== "auth";

// Exceeded skew clears only below this fraction of the threshold, so skew that hovers
// at the threshold does not flip the flag on every check.
const CLOCK_SKEW_CLEAR_FRACTION = 0.5;

type SkewFacts = Pick<StatusDetails, "clockSkew" | "clockSkewExceeded">;

const NO_SKEW: SkewFacts = { clockSkew: TimeSpan.ZERO, clockSkewExceeded: false };

// The skew is off by up to half the round trip. A check too slow to tell whether the
// skew is excessive keeps the last skew, unless the two differ by more than the
// round trip.
const skewFacts = (prev: Status, info: Info, config: Config): SkewFacts => {
  const { clockSkew, clockSkewExceeded } =
    prev.details.clusterKey === info.clusterKey ? prev.details : NO_SKEW;
  const limit = clockSkewExceeded
    ? config.clockSkewThreshold.mult(CLOCK_SKEW_CLEAR_FRACTION)
    : config.clockSkewThreshold;
  const error = info.roundTrip.div(2);
  const skew = info.clockSkew.abs();
  const exceeded = skew.greaterThan(limit.add(error));
  const inSync = skew.add(error).lessThanOrEqual(limit);
  const changed = info.clockSkew.sub(clockSkew).abs().greaterThan(info.roundTrip);
  if (exceeded || inSync || changed)
    return { clockSkew: info.clockSkew, clockSkewExceeded: exceeded };
  return { clockSkew, clockSkewExceeded };
};

const checkFacts = (
  prev: Status,
  info: Info,
  config: Config,
): Partial<StatusDetails> => ({
  clusterKey: info.clusterKey,
  nodeVersion: info.nodeVersion,
  nodeKey: info.nodeKey,
  coreName: info.coreName,
  // the check traverses the auth middleware, so a response is proof of auth
  authenticated: true,
  ...skewFacts(prev, info, config),
  clientServerCompatible: version.isCompatible(info.nodeVersion, config.clientVersion),
  license: info.license,
});

// Connected, with live updates refused. A settled outcome: only a policy change or an
// update of a linked Core lifts it, so the machine rests here instead of chasing the
// stream. The details keep an error about the release, which says how to lift it.
const enterStreamDenied = (
  prev: Status,
  error: Error | undefined,
  details: Partial<StatusDetails> = {},
): Status => {
  const release = LinkReleaseError.matches(error) ? error : undefined;
  return enter(
    prev,
    "warning",
    STREAM_DENIED,
    {
      ...details,
      streamDenied: true,
      streamLive: false,
      error: release,
      retry: null,
    },
    release?.message ?? STREAM_DENIED_DESCRIPTION,
  );
};

const isReleaseDenied = ({ details }: Status): boolean =>
  details.streamDenied && LinkReleaseError.matches(details.error);

const reduceCheckSuccess = (prev: Status, info: Info, config: Config): Status => {
  const { clusterKey } = prev.details;
  if (clusterKey !== "" && info.clusterKey !== clusterKey)
    return reduceClusterReplaced(prev, info, config);
  const facts = checkFacts(prev, info, config);
  if (info.license !== "ok")
    return enterError(prev, license.STATE_MESSAGES[info.license], {
      ...facts,
      reason: "unlicensed",
      error: licenseError(info.license),
      retry: null,
    });
  // reachable but the stream is still dark: the client re-demands it and we
  // stay degraded until it reports live. A parked self-healing error must lift
  // out of error: an unreachable or unlicensed one drives a short circuit that
  // would starve the very stream reopen this state waits on.
  if (config.requiresStream && !prev.details.streamLive) {
    const { streamDenied, nodeVersion, error } = prev.details;
    if (
      isReleaseDenied(prev) &&
      nodeVersion != null &&
      info.nodeVersion !== nodeVersion
    )
      return enter(prev, "loading", RECONNECTING, {
        ...facts,
        streamDenied: false,
        error: undefined,
      });
    if (streamDenied) return enterStreamDenied(prev, error, facts);
    if (prev.variant === "error" && isSelfHealing(prev.details.reason))
      return enter(prev, "loading", RECONNECTING, {
        ...facts,
        error: undefined,
        retry: null,
      });
    return update(prev, facts);
  }
  if (prev.variant === "success") return update(prev, { ...facts, retry: null });
  return enter(prev, "success", CONNECTED, {
    ...facts,
    error: undefined,
    retry: null,
  });
};

// The cluster answering the check is not the one previously contacted.
// Everything learned from the old cluster is void, so the machine returns to
// first contact: loading at epoch 0 with a dark stream.
const reduceClusterReplaced = (prev: Status, info: Info, config: Config): Status =>
  enter(prev, "loading", CONNECTING, {
    ...checkFacts(prev, info, config),
    streamLive: false,
    streamDenied: false,
    epoch: 0,
    error: undefined,
    retry: null,
  });

const reduceAuthFailure = (prev: Status, error: Error): Status => {
  // a later login with nothing to send must not hide why the credentials went away
  if (
    MissingCredentialsError.matches(error) &&
    prev.variant === "error" &&
    prev.details.reason === "auth"
  )
    return prev;
  return enterError(
    prev,
    AUTH_FAILED,
    { reason: "auth", error, authenticated: false, session: undefined, retry: null },
    error.message,
  );
};

const reduceCheckFailure = (
  prev: Status,
  error: Error,
  attempt: number,
  config: Config,
  info?: Info,
): Status => {
  if (info != null && !version.isCompatible(info.nodeVersion, config.clientVersion))
    return enterError(
      prev,
      INCOMPATIBLE,
      {
        ...checkFacts(prev, info, config),
        reason: "incompatible",
        error,
        authenticated: false,
        retry: null,
      },
      `Client ${config.clientVersion} cannot work with Core ${info.nodeVersion}.`,
    );
  // a busy Core did not reject the credentials, so the check runs again
  if (AuthError.matches(error) && !BusyError.matches(error))
    return reduceAuthFailure(prev, error);
  const escalating = prev.variant === "loading";
  if (escalating && attempt >= config.escalateAfter)
    return enterUnreachable(prev, { error });
  // an unlicensed or incompatible Core that stops answering is unreachable
  if (
    prev.variant === "success" ||
    prev.variant === "warning" ||
    (prev.variant === "error" &&
      (prev.details.reason === "unlicensed" || prev.details.reason === "incompatible"))
  )
    return enter(prev, "loading", RECONNECTING, { error });
  if (prev.variant === "error" && prev.details.reason === "unreachable")
    return enterUnreachable(prev, { error });
  return update(prev, { error });
};

const reduceStreamLive = (prev: Status): Status => {
  const parked = prev.variant === "error" && prev.details.reason !== "unreachable";
  // A stream opened under replaced credentials says nothing about the new ones.
  if (parked || !prev.details.authenticated)
    return update(prev, { streamLive: true, streamDenied: false });
  return enter(prev, "success", CONNECTED, {
    streamLive: true,
    streamDenied: false,
    error: undefined,
    retry: null,
  });
};

const reduceStreamDenied = (prev: Status, error?: Error): Status => {
  // The denial can come before the first check answers. The connection settles when a
  // check tells which cluster this is.
  if (prev.details.clusterKey === "")
    return update(prev, { streamDenied: true, streamLive: false, error });
  return enterStreamDenied(prev, error);
};

const reduceStreamDrop = (prev: Status, error?: Error): Status => {
  if (prev.variant !== "success") return update(prev, { streamLive: false });
  return enter(prev, "loading", RECONNECTING, { streamLive: false, error });
};

const reduceRetryExhausted = (prev: Status): Status => {
  if (prev.variant !== "loading") return update(prev, { retry: null });
  return enterUnreachable(prev, { retry: null });
};

/**
 * Folds an event into the connection status. Pure: every transition in the
 * lifecycle lives here and nowhere else. `disabled` is terminal.
 */
export const reduce = (prev: Status, event: Event, config: Config): Status => {
  if (prev.variant === "disabled") return prev;
  switch (event.type) {
    case "check.started":
      return update(prev, { checking: true });
    case "check.discarded":
      return update(prev, { checking: false });
    case "check.success":
      return update(reduceCheckSuccess(prev, event.info, config), { checking: false });
    case "check.failure":
      return update(
        // An update takes the Core away, so the stream gets a new try after a failure.
        reduceCheckFailure(
          isReleaseDenied(prev) ? update(prev, { streamDenied: false }) : prev,
          event.error,
          event.attempt,
          config,
          event.info,
        ),
        { checking: false },
      );
    case "stream.live":
      return reduceStreamLive(prev);
    case "stream.drop":
      return reduceStreamDrop(prev, event.error);
    case "stream.denied":
      return reduceStreamDenied(prev, event.error);
    case "auth.success":
      // a login after a rejected one brings the connection back up
      if (prev.variant === "error" && prev.details.reason === "auth")
        return enter(prev, "loading", CONNECTING, {
          authenticated: true,
          session: event.session,
          error: undefined,
        });
      return update(prev, { authenticated: true, session: event.session });
    case "auth.failure":
      return reduceAuthFailure(prev, event.error);
    case "epoch.advanced":
      return update(prev, { epoch: event.epoch });
    case "retry.scheduled":
      return update(prev, { retry: { attempt: event.attempt, nextAt: event.nextAt } });
    case "retry.exhausted":
      return reduceRetryExhausted(prev);
    case "retry.requested":
      // deliberately does not clear auth: it rests until the user supplies new
      // credentials
      if (prev.variant !== "error" || !isSelfHealing(prev.details.reason)) return prev;
      return enter(prev, "loading", CONNECTING);
    case "credentials.replaced":
      // the new user may hold the permissions the old one lacked
      return enter(prev, "loading", CONNECTING, {
        error: undefined,
        streamDenied: false,
        authenticated: false,
        session: undefined,
      });
    case "closed":
      return enter(prev, "disabled", "Closed", {
        streamLive: false,
        retry: null,
        checking: false,
      });
  }
};

// Fields that legitimately churn without meaning anything: the stamp moves on
// every advance and raw skew jitters on every successful check. Everything
// else is material, so new fields notify by default.
const comparable = ({ time: _, ...rest }: Status): unknown => ({
  ...rest,
  details: { ...rest.details, clockSkew: undefined },
});

const materialChange = (prev: Status, next: Status): boolean =>
  !deep.equal(comparable(prev), comparable(next));

/**
 * Folds the event and stamps the status time when the result is worth publishing.
 * @returns the next status and whether observers should be notified.
 */
export const advance = (
  prev: Status,
  event: Event,
  config: Config,
): [Status, boolean] => {
  const next = reduce(prev, event, config);
  if (!materialChange(prev, next)) return [next, false];
  return [{ ...next, time: TimeStamp.now() }, true];
};

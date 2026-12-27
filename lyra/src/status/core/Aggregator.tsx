// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type PropsWithChildren, useState } from "react";
import type { z } from "zod";

import { context } from "@/context";
import { useNow, useSyncedRef } from "@/hooks";
import {
  type Adder,
  type AsyncErrorHandler,
  createAsyncErrorHandler,
  createErrorHandler,
  type ErrorHandler,
  type Log,
} from "@/status/core/errorHandler";
import { create, type Crude, type Status } from "@/status/core/status";

interface Received {
  status: Status;
  /** When the aggregator got the status. Notifications expire from this time. */
  time: TimeStamp;
}

const [Context, useContext] = context.create<Received[]>({
  defaultValue: [],
  displayName: "Status.Context",
});

const [AdderContext, useAdder] = context.create<Adder>({
  defaultValue: () => {},
  displayName: "Status.AdderContext",
});
export { useAdder };

interface Handlers {
  error: ErrorHandler;
  async: AsyncErrorHandler;
}

const createHandlers = (add: Adder, log: Log): Handlers => ({
  error: createErrorHandler(add, log),
  async: createAsyncErrorHandler(add, log),
});

// Reads console.error at call time, so a test's replacement or a session recorder's
// wrapper applies without new handlers.
const printError: Log = (message) => console.error(message);

const [HandlersContext, useHandlers] = context.create<Handlers>({
  defaultValue: createHandlers(() => {}, printError),
  displayName: "Status.HandlersContext",
});

/** Props for {@link Aggregator}. */
export interface AggregatorProps extends PropsWithChildren {
  /** Statuses kept before the oldest are dropped. Defaults to 500. */
  maxHistory?: number;
  /** Prints each error reported through an error handler. Defaults to console.error. */
  log?: Log;
  /** Called with each status the aggregator gets, from any adder. */
  onAdd?: (status: Status) => void;
}

const TRUNCATE_FACTOR = 0.9;

/**
 * Collects statuses from its subtree and hands them to {@link useNotifications} and
 * the status list. Mount one near the root of the app.
 */
export const Aggregator = ({
  children,
  maxHistory = 500,
  log = printError,
  onAdd,
}: AggregatorProps) => {
  const [received, setReceived] = useState<Received[]>([]);
  if (received.length > maxHistory)
    setReceived(received.slice(0, Math.floor(maxHistory * TRUNCATE_FACTOR)));
  const handleAdd: Adder = (spec) => {
    const next = { status: create(spec), time: TimeStamp.now() };
    onAdd?.(next.status);
    setReceived((prev) => [
      next,
      ...prev.filter(({ status }) => status.key != next.status.key),
    ]);
  };
  const handlers = createHandlers(handleAdd, log);
  return (
    <Context value={received}>
      <AdderContext value={handleAdd}>
        <HandlersContext value={handlers}>{children}</HandlersContext>
      </AdderContext>
    </Context>
  );
};

/** Props for {@link AdderScope}. */
export interface AdderScopeProps extends PropsWithChildren {
  /** Changes each status that the subtree adds, before the aggregator gets it. */
  change: (spec: Crude) => Crude;
}

/** Changes each status of its subtree, such as to say where it comes from. */
export const AdderScope = ({ change, children }: AdderScopeProps) => {
  const parent = useAdder();
  const add: Adder = (spec) => parent(change(spec as Crude) as typeof spec);
  const handlers = createHandlers(add, printError);
  return (
    <AdderContext value={add}>
      <HandlersContext value={handlers}>{children}</HandlersContext>
    </AdderContext>
  );
};

/**
 * @returns a handler that turns a caught error into an error status on the enclosing
 * {@link Aggregator}. Use it in place of `console.error` in a UI path.
 *
 * @example handleError(err, "Failed to save range");
 */
export const useErrorHandler = (): ErrorHandler => useHandlers().error;

/**
 * @returns a handler that runs an async function and reports a rejection as an error
 * status. Use it wherever an effect or a click handler would otherwise float a promise.
 */
export const useAsyncErrorHandler = (): AsyncErrorHandler => useHandlers().async;

/** A status shown as a notification, with how many identical ones it stands for. */
export type NotificationSpec<Details extends z.ZodType = z.ZodNever> =
  Status<Details> & { count: number };

/** Return value for {@link useNotifications}. */
export interface UseNotificationsReturn<Details extends z.ZodType = z.ZodNever> {
  statuses: NotificationSpec<Details>[];
  /** Hides one notification for good. */
  silence: (key: string) => void;
  silenceAll: () => void;
}

/** @returns a string that is equal for statuses that a notification shows as one. */
export const identity = ({ variant, name, message, description }: Status): string =>
  JSON.stringify([variant, name, message, description]);

const DEFAULT_EXPIRATION = TimeSpan.seconds(7);

interface UseNotificationsProps {
  expiration?: CrudeTimeSpan;
}

// A `{}` default makes a new object on each call, so the compiler cannot cache the
// values read from it.
const NO_PROPS: UseNotificationsProps = {};

const group = (
  received: Received[],
  threshold: TimeStamp,
  silencedKeys: Set<string>,
): NotificationSpec[] => {
  const active = received
    .filter(
      ({ status, time }) => time.after(threshold) && !silencedKeys.has(status.key),
    )
    .map(({ status }) => status);
  const grouped = active.reduce((acc, status) => {
    const key = identity(status);
    if (!acc.has(key)) {
      acc.set(key, { ...status, count: 1 });
      return acc;
    }
    const existing = acc.get(key)!;
    acc.set(key, {
      ...existing,
      count: existing.count + 1,
      time: status.time.after(existing.time) ? status.time : existing.time,
    });
    return acc;
  }, new Map<string, NotificationSpec>());
  return Array.from(grouped.values());
};

/** @returns when the next shown status expires, or null when none is shown. */
const nextExpiry = (
  received: Received[],
  now: TimeStamp,
  expiration: CrudeTimeSpan,
  silencedKeys: Set<string>,
): TimeStamp | null =>
  received.reduce<TimeStamp | null>((next, { status, time }) => {
    const expiry = time.add(expiration);
    if (silencedKeys.has(status.key) || !expiry.after(now)) return next;
    return next == null || expiry.before(next) ? expiry : next;
  }, null);

/**
 * @returns the statuses recent enough to show as notifications, with identical ones
 * folded into a single entry carrying a count. They drop off on their own after the
 * expiration, counted from when the aggregator got each status, not from its time.
 */
export const useNotifications = ({
  expiration = DEFAULT_EXPIRATION,
}: UseNotificationsProps = NO_PROPS): UseNotificationsReturn => {
  const received = useContext();
  const [silencedKeys, setSilencedKeys] = useState<Set<string>>(() => new Set());
  const now = useNow((now) => nextExpiry(received, now, expiration, silencedKeys));
  const statusesRef = useSyncedRef(received.map(({ status }) => status));

  const filtered = group(received, now.sub(expiration), silencedKeys);

  const silence = (key: string) => {
    setSilencedKeys((prev) => {
      const next = new Set<string>();
      const existing = statusesRef.current.find(({ key: k }) => k === key);
      if (!prev.has(key)) next.add(key);
      if (existing != null) {
        const id = identity(existing);
        statusesRef.current
          .filter((status) => identity(status) === id)
          .forEach((status) => next.add(status.key));
      }
      if (next.size == 0) return prev;
      return new Set([...next, ...prev]);
    });
  };

  const silenceAll = () => {
    setSilencedKeys((prev) => {
      const next = new Set(prev);
      statusesRef.current.forEach(({ key }) => next.add(key));
      return next;
    });
  };

  return { statuses: filtered, silence, silenceAll };
};

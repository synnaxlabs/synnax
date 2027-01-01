// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, status, Synnax as Client } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { useEffect } from "react";

/**
 * What a status is for, which decides if it notifies. A reply answers a command, an
 * alarm is a status that no feature owns, and a state is the condition of a thing.
 */
export type Kind = "reply" | "alarm" | "state";

/** Parameters for {@link Rule.inUse}. */
export interface InUseParams {
  client: Client;
  /** The key of the thing that owns the status, or of the status if nothing does. */
  key: string;
}

/**
 * Resolves whether a focused window shows a tab of the resource, or an open modal of
 * this window shows its state.
 */
export type IsShown = (id: resource.ID) => Promise<boolean>;

/** Parameters for {@link Rule.statesInPlace} and {@link Rule.repliesInPlace}. */
export interface PlaceParams extends InUseParams {
  isShown: IsShown;
}

/** How the statuses of the things of one feature notify. */
export interface Rule {
  /** @returns the kind of one of the feature's statuses. */
  kind: (status: status.Status) => Kind;
  /**
   * @returns whether the thing that a state is about is in use. Runs only when a
   * problem starts on its status. Leave it out when the thing is always in use.
   */
  inUse?: (params: InUseParams) => Promise<boolean>;
  /**
   * @returns whether a place on screen shows the state of the thing. Runs only when a
   * problem of a thing in use would notify: when it starts, or when it is due for a
   * delayed warning; when a later write changes the variant or text of a problem that
   * notifies; and when a warning turns into an error. Leave it out when no place shows
   * the state.
   */
  statesInPlace?: (params: PlaceParams) => Promise<boolean>;
  /**
   * @returns whether the place that sent a command to the thing shows its reply, so the
   * reply never notifies. Runs only for a reply that would notify. Leave it out when
   * every reply of the thing notifies.
   */
  repliesInPlace?: (params: PlaceParams) => Promise<boolean>;
  /** Whether a warning notifies only if its problem is still open after 5 s. */
  warningsDelayed?: boolean;
  /**
   * Whether a problem that notified stays silent until it ends, its name or message
   * changes, or it turns from a warning into an error. A new cause that only the
   * description tells then never notifies, so set it only when a place shows the cause.
   */
  descriptionsSilent?: boolean;
}

/** The rule of each feature, by the resource type of the things that own statuses. */
export type Rules = Partial<Record<resource.Type, Rule>>;

/**
 * The rule of each feature for the statuses that no thing owns, by the prefix of their
 * keys. A status that no thing owns and no prefix matches is an alarm.
 */
export type KeyRules = Record<string, Rule>;

const WARNING_DELAY = TimeSpan.seconds(5);
const PROBLEM_VARIANTS: status.Variant[] = ["warning", "error"];
const ROUTINE_VARIANTS: status.Variant[] = ["success", "loading", "disabled"];

interface Owner {
  rule: Rule;
  key: string;
}

const getOwner = (
  rules: Rules,
  keyRules: KeyRules,
  { key, owner }: status.Status,
): Owner | null => {
  if (owner == null) {
    const prefix = Object.keys(keyRules).find((p) => key.startsWith(p));
    return prefix == null ? null : { rule: keyRules[prefix], key };
  }
  const rule = rules[owner.type];
  if (rule == null) return null;
  return { rule, key: owner.key };
};

interface Problem {
  status: status.Status;
  /** Whether its thing is in use. Undefined while the check runs. */
  inUse?: boolean;
  /**
   * Whether no place on screen showed it at the latest place check. Undefined until a
   * check answers, and while one runs.
   */
  notifies?: boolean;
  /** The count of place checks. Only the latest one settles the problem. */
  checks: number;
  /** True until the delay of a rule with delayed warnings ends. */
  delayed: boolean;
  shown: boolean;
  timer?: ReturnType<typeof setTimeout>;
}

interface ForwarderParams {
  client: Client;
  rules: Rules;
  keyRules: KeyRules;
  isShown: IsShown;
  add: Status.Adder;
}

interface Forwarder {
  write: (status: status.Status) => void;
  /** Closes the problem of a deleted status. */
  remove: (key: status.Key) => void;
  stop: () => void;
}

const createForwarder = ({
  client,
  rules,
  keyRules,
  isShown,
  add,
}: ForwarderParams): Forwarder => {
  const problems = new Map<status.Key, Problem>();
  // The reply on each key whose check is in flight. A newer status on the key ends it.
  const replies = new Map<status.Key, status.Status>();

  const held = (problem: Problem): boolean =>
    !problem.shown && problem.delayed && problem.status.variant === "warning";

  const show = (problem: Problem): void => {
    if (problem.notifies !== true || held(problem)) return;
    problem.shown = true;
    add(problem.status);
  };

  const close = (key: status.Key): void => {
    clearTimeout(problems.get(key)?.timer);
    problems.delete(key);
  };

  // A newer status replaces the notification on its key, so an older one must not show.
  const retire = (key: status.Key): void => {
    if (problems.get(key)?.shown === false) close(key);
  };

  const current = (problem: Problem): boolean =>
    problems.get(problem.status.key) === problem;

  const settle = (problem: Problem, notifies: boolean): void => {
    problem.notifies = notifies;
    show(problem);
  };

  // Each check only filters noise, so a failed check lets the problem through.
  const checkPlace = (problem: Problem, { rule, key }: Owner): void => {
    // A held warning would not notify now, so its place counts only when it is due.
    if (held(problem)) return;
    if (rule.statesInPlace == null) {
      settle(problem, true);
      return;
    }
    problem.notifies = undefined;
    const check = ++problem.checks;
    const latest = (): boolean => current(problem) && problem.checks === check;
    void rule.statesInPlace({ client, key, isShown }).then(
      (inPlace) => {
        if (latest()) settle(problem, !inPlace);
      },
      (exc: unknown) => {
        if (!latest()) return;
        const where = `failed to check where the state ${problem.status.key} shows`;
        console.error(where, exc);
        settle(problem, true);
      },
    );
  };

  const open = (stat: status.Status, owner: Owner): void => {
    const { rule, key } = owner;
    const problem: Problem = {
      status: stat,
      checks: 0,
      delayed: rule.warningsDelayed === true,
      shown: false,
    };
    problems.set(stat.key, problem);
    if (problem.delayed)
      problem.timer = setTimeout(() => {
        problem.delayed = false;
        // A problem that notified, or that a place showed when it would notify, is
        // decided.
        const decided = problem.shown || problem.notifies === false;
        if (!decided && problem.inUse === true) checkPlace(problem, owner);
      }, WARNING_DELAY.milliseconds);
    const markInUse = (): void => {
      problem.inUse = true;
      checkPlace(problem, owner);
    };
    if (rule.inUse == null) {
      markInUse();
      return;
    }
    void rule.inUse({ client, key }).then(
      (inUse) => {
        if (!current(problem)) return;
        if (inUse) markInUse();
        else problem.inUse = false;
      },
      (exc: unknown) => {
        if (!current(problem)) return;
        console.error(`failed to check if the thing of ${stat.key} is in use`, exc);
        markInUse();
      },
    );
  };

  const notifyReply = (stat: status.Status, { rule, key }: Owner): void => {
    if (rule.repliesInPlace == null) {
      add(stat);
      return;
    }
    replies.set(stat.key, stat);
    const settle = (): boolean => {
      if (replies.get(stat.key) !== stat) return false;
      replies.delete(stat.key);
      return true;
    };
    void rule.repliesInPlace({ client, key, isShown }).then(
      (inPlace) => {
        if (settle() && !inPlace) add(stat);
      },
      // The check only filters noise, so a reply whose check fails still shows.
      (exc: unknown) => {
        if (!settle()) return;
        console.error(`failed to check where the reply ${stat.key} shows`, exc);
        add(stat);
      },
    );
  };

  const write = (stat: status.Status): void => {
    replies.delete(stat.key);
    const owner = getOwner(rules, keyRules, stat);
    const kind = owner?.rule.kind(stat) ?? "alarm";
    if (kind !== "state") retire(stat.key);
    if (owner == null || kind === "alarm") {
      add(stat);
      return;
    }
    const bad = PROBLEM_VARIANTS.includes(stat.variant);
    if (!bad) close(stat.key);
    if (kind === "reply") {
      if (!ROUTINE_VARIANTS.includes(stat.variant)) notifyReply(stat, owner);
      return;
    }
    if (!bad) return;
    const problem = problems.get(stat.key);
    if (problem == null) {
      open(stat, owner);
      return;
    }
    // A problem that turns from a warning into an error is news, even where the warning
    // showed in place.
    const worse = problem.status.variant === "warning" && stat.variant === "error";
    const { name, message } = problem.status;
    const silent =
      owner.rule.descriptionsSilent === true &&
      name === stat.name &&
      message === stat.message;
    const changed =
      !silent && Status.identity(problem.status) !== Status.identity(stat);
    problem.status = stat;
    if (problem.inUse === true && (worse || (problem.notifies === true && changed)))
      checkPlace(problem, owner);
  };

  const stop = (): void => {
    replies.clear();
    for (const { timer } of problems.values()) clearTimeout(timer);
    problems.clear();
  };

  const remove = (key: status.Key): void => {
    close(key);
    replies.delete(key);
  };

  return { write, remove, stop };
};

/**
 * Notifies the status writes that the Core streams, by kind. A reply notifies unless it
 * is a success, loading, or disabled status, or the place that sent its command shows
 * it. An alarm notifies at once. A state notifies only when it is a warning or an
 * error, its thing is in use, and no place on screen shows it at the time it would
 * notify. A later write of the problem notifies only if the variant, name, message, or
 * description changed. {@link Rule.descriptionsSilent} narrows that for a problem that
 * notified. A problem that a place showed when it would notify stays silent until it
 * turns from a warning into an error. A delayed warning would notify only if its status
 * is still bad 5 s after the problem starts. Mount it once, in the main window.
 * @param rules - The rules of the features whose things own statuses.
 * @param keyRules - The rules of the features whose statuses no thing owns.
 * @param isShown - Passed to {@link Rule.statesInPlace} and
 * {@link Rule.repliesInPlace}.
 */
export const useForward = (
  rules: Rules,
  keyRules: KeyRules,
  isShown: IsShown,
): void => {
  const client = Synnax.use();
  const add = Status.useAdder();
  useEffect(() => {
    if (client == null) return;
    const forwarder = createForwarder({ client, rules, keyRules, isShown, add });
    const removeWriteListener = client.statuses.onWrite(forwarder.write);
    const removeDeleteListener = client.statuses.onDelete(forwarder.remove);
    return () => {
      removeWriteListener();
      removeDeleteListener();
      forwarder.stop();
    };
  }, [client, rules, keyRules, isShown, add]);
};

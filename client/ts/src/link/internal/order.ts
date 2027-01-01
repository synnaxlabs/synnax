// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeSpan,
  errors,
  semver,
  sleep,
  strings,
  TimeSpan,
} from "@synnaxlabs/x";

import { AccessDeniedError, isRefusal, LinkError, LinkReleaseError } from "@/errors";
import type { installation } from "@/installation";
import type { LinkedCaller, UpdateCaller } from "@/link/internal/caller";
import { isCurrent } from "@/link/internal/driver";
import {
  type PlannedCore,
  type PlannedDriver,
  sortUpdates,
} from "@/link/internal/plan";
import type { Key } from "@/link/types.gen";
import type { rack } from "@/rack";

/**
 * Why the order stopped at a Core:
 * - `unreachable`: it did not answer before the update, so nothing was asked of it.
 * - `blocked`: it does not let this connection update it.
 * - `busy`: another update of it goes on or waits.
 * - `new_activity`: an update would stop an activity that the plan does not name, so
 *   nothing was asked of it.
 * - `refused`: it refused the request.
 * - `not_started`: it answers, and no update goes on.
 * - `failed`: the update failed. The Core has its earlier release.
 * - `not_back`: it did not come back with the new release in time.
 * - `disk_full`: it has the new release and cannot save data.
 * - `driver`: one of its Drivers did not update.
 */
export type UpdateStop =
  | "unreachable"
  | "blocked"
  | "busy"
  | "new_activity"
  | "refused"
  | "not_started"
  | "failed"
  | "not_back"
  | "disk_full"
  | "driver";

/**
 * Where a Driver is in the update. A link between two minor releases does not pass the
 * update of a Driver, so such a Driver updates `later`, after the last Core. One that
 * is `left` keeps its release: a link still does not pass its update at the end, or it
 * cannot replace itself. The order goes on past both.
 */
export type DriverStage =
  "waiting" | "updating" | "done" | "later" | "left" | "stopped";

/** Where a Core is in the update. */
export type CoreStage = "waiting" | "updating" | "drivers" | "done" | "stopped";

export interface DriverProgress {
  driver: PlannedDriver;
  stage: DriverStage;
  /** What the Core or the Driver said about a Driver that did not update. */
  detail?: string;
}

export interface CoreProgress {
  core: PlannedCore;
  stage: CoreStage;
  /** The step of the update that the Core showed last. */
  step?: string;
  drivers: DriverProgress[];
  /** Why the order stopped here. Present only when stage is `stopped`. */
  stop?: UpdateStop;
  /** What the Core said about it. */
  detail?: string;
}

export interface UpdateInOrderParams {
  client: UpdateCaller;
  /** The Cores to update, from {@link planUpdate}. */
  cores: PlannedCore[];
  /** The release to update to. */
  version: string;
  /** Receives where each Core is, in order, after each change. */
  onChange?: (progress: CoreProgress[]) => void;
  /**
   * Ends the order before the next Core. The Core in work is still watched to its end,
   * with its Drivers.
   */
  signal?: AbortSignal;
  /** The time between two reads. Defaults to one second. */
  interval?: CrudeTimeSpan;
  /**
   * The longest that a Core or a Driver can take to come back. Defaults to ten minutes.
   * An update that a Core still shows as going on has no limit.
   */
  patience?: CrudeTimeSpan;
}

/** Ends the update of a Core, and the order with it. */
class Stop extends Error {
  readonly reason: UpdateStop;
  readonly detail?: string;

  constructor(reason: UpdateStop, detail?: string, options?: ErrorOptions) {
    super(detail, options);
    this.reason = reason;
    this.detail = detail;
  }
}

const messageOf = (error: unknown): string => errors.fromUnknown(error).message;

/** Waits between reads, and gives up once nothing good came for a time. */
class Watch {
  private readonly interval: TimeSpan;
  private readonly patience: TimeSpan;
  private since = performance.now();

  constructor({ interval = TimeSpan.SECOND, patience }: UpdateInOrderParams) {
    this.interval = new TimeSpan(interval);
    this.patience = new TimeSpan(patience ?? TimeSpan.minutes(10));
  }

  /** Starts the time again. */
  reset(): void {
    this.since = performance.now();
  }

  /** @returns false once the time is over, else true after the interval. */
  async wait(): Promise<boolean> {
    if (performance.now() - this.since > this.patience.milliseconds) return false;
    await sleep.sleep(this.interval);
    return true;
  }
}

/**
 * Sends a request at most once.
 * @returns the text of an error that leaves open whether the Core works on the request.
 * The caller reads the state to find out.
 * @throws {Stop} if the Core refused the request or never got it.
 */
const sendOnce = async (send: () => Promise<void>): Promise<string | undefined> => {
  try {
    await send();
    return undefined;
  } catch (error) {
    const failure = errors.fromUnknown(error);
    if (isRefusal(failure)) throw new Stop("refused", failure.message);
    if (LinkError.matches(failure)) throw new Stop("unreachable", failure.message);
    return failure.message;
  }
};

type Change = (change: Partial<Omit<CoreProgress, "core">>) => void;

const readBefore = async (
  client: installation.Client,
): Promise<installation.UpdateState> => {
  let info: installation.UpdateState | null;
  try {
    info = await client.retrieveUpdate();
  } catch (error) {
    const reason = AccessDeniedError.matches(error) ? "blocked" : "unreachable";
    throw new Stop(reason, messageOf(error));
  }
  if (info == null) throw new Stop("blocked", "no_service");
  return info;
};

/**
 * Asks the Core for the update, unless it already works on this one.
 * @returns the text of an error that leaves open whether the Core got the request.
 */
const request = async (
  client: installation.Client,
  { state, update, updateBlocks, refusedVersion }: installation.UpdateState,
  { activities }: PlannedCore,
  version: string,
): Promise<string | undefined> => {
  if (updateBlocks.length > 0) throw new Stop("blocked", updateBlocks.join(", "));
  if (refusedVersion === version) throw new Stop("refused");
  const isWaiting = update?.phase === "waiting";
  if (isWaiting || update?.phase === "running") {
    if (update.undo || update.to !== version) throw new Stop("busy");
    if (!isWaiting) return undefined;
  }
  const started = state.activities.filter(
    ({ type, name }) => !activities.some((a) => a.type === type && a.name === name),
  );
  if (started.length > 0) {
    const names = strings.naturalLanguageJoin(started.map(({ name }) => name));
    throw new Stop("new_activity", `The update would also stop ${names}.`);
  }
  if (isWaiting) return await sendOnce(async () => await client.resumeUpdate());
  return await sendOnce(async () => await client.update(version));
};

/** Updates one Core, and resolves once it serves with the release. */
const updateCore = async (
  client: installation.Client,
  core: PlannedCore,
  version: string,
  watch: Watch,
  change: Change,
): Promise<void> => {
  const before = await readBefore(client);
  if (semver.newer(before.state.version, version))
    throw new Stop("blocked", `It has the newer release ${before.state.version}.`);
  let requestError: string | undefined;
  if (!semver.equal(before.state.version, version)) {
    change({ stage: "updating" });
    requestError = await request(client, before, core, version);
  }
  // A Core shows its last update until another one starts.
  const isEarlier = ({ phase, started }: NonNullable<typeof before.update>): boolean =>
    phase === "done" ||
    (phase === "failed" &&
      before.update?.phase === "failed" &&
      started.equals(before.update.started));

  let answersOld = true;
  let readError: string | undefined;
  watch.reset();
  do {
    let info: installation.UpdateState | null;
    try {
      info = await client.retrieveUpdate();
    } catch (error) {
      // A Core that restarts, or the link to it, fails in many ways.
      readError = messageOf(error);
      answersOld = false;
      continue;
    }
    readError = undefined;
    if (info == null) continue;
    const { state, update } = info;
    if (semver.equal(state.version, version)) {
      answersOld = false;
      if (state.phase !== "running") continue;
      if (state.diskFull) throw new Stop("disk_full");
      return;
    }
    answersOld = true;
    if (update == null || update.phase === "waiting" || isEarlier(update)) continue;
    if (update.phase === "failed") throw new Stop("failed", update.error);
    change({ step: update.step });
    watch.reset();
  } while (await watch.wait());
  if (answersOld) throw new Stop("not_started", requestError);
  throw new Stop("not_back", readError);
};

/**
 * Updates one Driver to the release that its Core serves.
 * @returns where the Driver is after it, and why when it does not have the release.
 */
const updateDriver = async (
  client: UpdateCaller["racks"],
  { key, tasks }: PlannedDriver,
  watch: Watch,
): Promise<Omit<DriverProgress, "driver">> => {
  let detail: string | undefined;
  let isSent = false;
  let endedBefore: string | undefined;
  watch.reset();
  do {
    let state: rack.update.State;
    try {
      state = await client.retrieveUpdate(key);
    } catch (error) {
      detail = messageOf(error);
      if (LinkReleaseError.matches(error)) return { stage: "later", detail };
      continue;
    }
    const { version, check, requested, ended } = state;
    if (version == null)
      return { stage: "left", detail: "Its Core serves no release of the Driver." };
    if (requested != null) {
      // The Core keeps the request of a Driver that stopped for it and is gone.
      if (check != null) watch.reset();
      continue;
    }
    if (check == null) continue;
    if (isCurrent(check.version, version)) return { stage: "done" };
    if (isSent) {
      if (ended?.failure == null || ended.request.key === endedBefore) continue;
      const { message, description } = ended.failure;
      throw new Stop("driver", `${message}. ${description}`);
    }
    if (!check.updatable)
      return { stage: "left", detail: "It does not run as a service." };
    isSent = true;
    endedBefore = ended?.request.key;
    try {
      detail = await sendOnce(
        async () =>
          await client.requestUpdate(key, {
            version,
            tasks: tasks.map(({ key }) => key),
          }),
      );
    } catch (error) {
      throw new Stop("driver", messageOf(error));
    }
    watch.reset();
  } while (await watch.wait());
  throw new Stop("driver", detail);
};

/** Opens the client of the Core at the end of the path, and closes it after use. */
const withCaller = async (
  client: UpdateCaller,
  [first, ...rest]: Key[],
  act: (client: UpdateCaller) => Promise<void>,
): Promise<void> => {
  if (first == null) return await act(client);
  let linked: LinkedCaller;
  try {
    linked = await client.links.open(first);
  } catch (error) {
    throw new Stop("unreachable", messageOf(error), { cause: error });
  }
  try {
    await withCaller(linked, rest, act);
  } finally {
    await linked.close();
  }
};

/**
 * Updates linked Cores one at a time, each with its Drivers: the farthest Core first,
 * and the Core of the client last. It stops at the first Core that is not healthy. Such
 * a Core does not serve with the new release, or has a Driver that did not update. The
 * Cores before it keep the new release. After the last Core, it goes back to the
 * Drivers whose update no link passed before.
 *
 * It asks each Core only once. When the answer is lost, it reads the state of the Core
 * to find out what happened. To go on after a stop, make a new plan: a Core that has
 * the release is done at once, and only its Drivers can still update.
 * @returns where each Core is at the end, in order.
 */
export const updateInOrder = async (
  params: UpdateInOrderParams,
): Promise<CoreProgress[]> => {
  const { client, cores, version, onChange, signal } = params;
  const watch = new Watch(params);
  let progress = sortUpdates(cores).map((core): CoreProgress => ({
    core,
    stage: "waiting",
    drivers: (core.drivers ?? []).map((driver) => ({ driver, stage: "waiting" })),
  }));

  const changeAt = (at: number, change: Parameters<Change>[0]): void => {
    progress = progress.map((p, i) => (i === at ? { ...p, ...change } : p));
    onChange?.(progress);
  };

  const updateDrivers = async (
    at: number,
    racks: UpdateCaller["racks"],
    from: DriverStage,
  ): Promise<void> => {
    for (const { driver, stage } of progress[at].drivers) {
      if (stage !== from) continue;
      const change = (update: Omit<DriverProgress, "driver">): void =>
        changeAt(at, {
          stage: "drivers",
          step: undefined,
          drivers: progress[at].drivers.map((d) =>
            d.driver.key === driver.key ? { driver, ...update } : d,
          ),
        });
      change({ stage: "updating" });
      try {
        change(await updateDriver(racks, driver, watch));
      } catch (error) {
        if (error instanceof Stop) change({ stage: "stopped", detail: error.detail });
        throw errors.fromUnknown(error);
      }
    }
  };

  const updateAt = async (at: number): Promise<void> => {
    const { core } = progress[at];
    await withCaller(client, core.path, async ({ installation, racks }) => {
      await updateCore(installation, core, version, watch, (change) =>
        changeAt(at, change),
      );
      await updateDrivers(at, racks, "waiting");
    });
  };

  const updateLater = async (at: number): Promise<void> => {
    let detail: string | undefined;
    watch.reset();
    do
      try {
        await withCaller(client, progress[at].core.path, async ({ racks }) => {
          await updateDrivers(at, racks, "later");
        });
        return;
      } catch (error) {
        if (!(error instanceof Stop) || error.reason !== "unreachable")
          throw errors.fromUnknown(error);
        // A Core on the way keeps its earlier release, so these Drivers keep theirs.
        if (LinkReleaseError.matches(error.cause)) return;
        // The last Core came back a moment ago, and its links can still be down.
        ({ detail } = error);
      }
    while (await watch.wait());
    throw new Stop("driver", detail);
  };

  /** Does one step of a Core. @returns false when the order ends at it. */
  const tryAt = async (
    at: number,
    act: (at: number) => Promise<void>,
  ): Promise<boolean> => {
    if (signal?.aborted === true) return false;
    try {
      await act(at);
    } catch (error) {
      if (!(error instanceof Stop)) throw errors.fromUnknown(error);
      changeAt(at, { stage: "stopped", stop: error.reason, detail: error.detail });
      return false;
    }
    changeAt(at, { stage: "done", step: undefined });
    return true;
  };

  const updateAll = async (): Promise<void> => {
    for (const at of progress.keys()) if (!(await tryAt(at, updateAt))) return;
    for (const at of progress.keys())
      if (
        progress[at].drivers.some(({ stage }) => stage === "later") &&
        !(await tryAt(at, updateLater))
      )
        return;
  };

  await updateAll();
  return progress.map((p) => ({
    ...p,
    drivers: p.drivers.map((d) => (d.stage === "later" ? { ...d, stage: "left" } : d)),
  }));
};

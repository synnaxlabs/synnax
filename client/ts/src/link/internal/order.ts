// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, errors, semver, sleep, TimeSpan } from "@synnaxlabs/x";

import { AccessDeniedError, isRefusal, LinkError, LinkReleaseError } from "@/errors";
import { installation } from "@/installation/internal";
import type { LinkedCaller, UpdateCaller } from "@/link/internal/caller";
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
  | "refused"
  | "not_started"
  | "failed"
  | "not_back"
  | "disk_full"
  | "driver";

/**
 * Where a Driver is in the update. A Driver that is `left` keeps its release: a link
 * between two minor releases does not pass its update, or it cannot replace itself. The
 * order goes on past it.
 */
export type DriverStage = "waiting" | "updating" | "done" | "left" | "stopped";

/** Where a Core is in the update. */
export type CoreStage = "waiting" | "updating" | "drivers" | "done" | "stopped";

export interface DriverProgress {
  driver: PlannedDriver;
  stage: DriverStage;
  /** What the Core or the Driver said about a Driver that stopped or is left. */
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
   * Ends the order. A request that a Core already has goes on alone, and no other one
   * starts.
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

  constructor(reason: UpdateStop, detail?: string) {
    super(detail);
    this.reason = reason;
    this.detail = detail;
  }
}

/** Ends the order because the person asked for it. */
class Aborted extends Error {}

const messageOf = (error: unknown): string => errors.fromUnknown(error).message;

/** Waits between reads, and gives up once nothing good came for a time. */
class Watch {
  private readonly signal?: AbortSignal;
  private readonly interval: TimeSpan;
  private readonly patience: TimeSpan;
  private since = performance.now();

  constructor({ signal, interval = TimeSpan.SECOND, patience }: UpdateInOrderParams) {
    this.signal = signal;
    this.interval = new TimeSpan(interval);
    this.patience = new TimeSpan(patience ?? TimeSpan.minutes(10));
  }

  /** Throws when the person ended the order. */
  check(): void {
    if (this.signal?.aborted === true) throw new Aborted();
  }

  /** Starts the time again. */
  reset(): void {
    this.since = performance.now();
  }

  /** @returns false once the time is over, else true after the interval. */
  async wait(): Promise<boolean> {
    if (performance.now() - this.since > this.patience.milliseconds) return false;
    await sleep.sleep(this.interval);
    this.check();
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
    info = await installation.retrieveUpdate(client);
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
  { update, updateBlocks, refusedVersion }: installation.UpdateState,
  version: string,
): Promise<string | undefined> => {
  if (updateBlocks.length > 0) throw new Stop("blocked", updateBlocks.join(", "));
  if (refusedVersion === version) throw new Stop("refused");
  const isWaiting = update?.phase === "waiting";
  if (isWaiting || update?.phase === "running") {
    if (update.undo || update.to !== version) throw new Stop("busy");
    if (!isWaiting) return undefined;
    return await sendOnce(async () => await client.resumeUpdate());
  }
  return await sendOnce(async () => await client.update(version));
};

/** Updates one Core, and resolves once it serves with the release. */
const updateCore = async (
  client: installation.Client,
  version: string,
  watch: Watch,
  change: Change,
): Promise<void> => {
  const before = await readBefore(client);
  if (semver.newer(before.state.version, version))
    throw new Stop("blocked", `It has the newer release ${before.state.version}.`);
  let requestError: string | undefined;
  if (!semver.equal(before.state.version, version)) {
    watch.check();
    change({ stage: "updating" });
    requestError = await request(client, before, version);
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
      info = await installation.retrieveUpdate(client);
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

/** A Driver that has a newer patch than its Core keeps it, as its own update does. */
const isCurrent = (driver: string, core: string): boolean =>
  semver.equal(driver, core, { patchIgnored: true }) && !semver.older(driver, core);

/**
 * Updates one Driver to the release that its Core serves.
 * @returns why the Driver keeps its release, or undefined when it has the new one.
 */
const updateDriver = async (
  client: UpdateCaller["racks"],
  { key, tasks }: PlannedDriver,
  watch: Watch,
): Promise<string | undefined> => {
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
      if (LinkReleaseError.matches(error)) return detail;
      continue;
    }
    const { version, check, requested, ended } = state;
    if (version == null) return "Its Core serves no release of the Driver.";
    if (requested != null) {
      // The Core keeps the request of a Driver that stopped for it and is gone.
      if (check != null) watch.reset();
      continue;
    }
    if (check == null) continue;
    if (isCurrent(check.version, version)) return undefined;
    if (isSent) {
      if (ended?.failure == null || ended.request.key === endedBefore) continue;
      const { message, description } = ended.failure;
      throw new Stop("driver", `${message}. ${description}`);
    }
    if (!check.updatable) return "It does not run as a service.";
    watch.check();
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
    throw new Stop("unreachable", messageOf(error));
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
 * Cores before it keep the new release.
 *
 * It asks each Core only once. When the answer is lost, it reads the state of the Core
 * to find out what happened. To go on after a stop, make a new plan: a Core that has
 * the release is done at once, and only its Drivers can still update.
 * @returns where each Core is at the end, in order.
 */
export const updateInOrder = async (
  params: UpdateInOrderParams,
): Promise<CoreProgress[]> => {
  const { client, cores, version, onChange } = params;
  const watch = new Watch(params);
  let progress = sortUpdates(cores).map((core): CoreProgress => ({
    core,
    stage: "waiting",
    drivers: (core.drivers ?? []).map((driver) => ({ driver, stage: "waiting" })),
  }));

  const updateAt = async (
    at: number,
    { core, drivers }: CoreProgress,
  ): Promise<void> => {
    const change: Change = (change) => {
      progress = progress.map((p, i) => (i === at ? { ...p, ...change } : p));
      onChange?.(progress);
    };
    const changeDriver = (
      key: rack.Key,
      update: Omit<DriverProgress, "driver">,
    ): void => {
      drivers = drivers.map((d) => (d.driver.key === key ? { ...d, ...update } : d));
      change({ stage: "drivers", step: undefined, drivers });
    };
    try {
      await withCaller(client, core.path, async (caller) => {
        await updateCore(caller.installation, version, watch, change);
        if (drivers.length > 0) change({ stage: "drivers", step: undefined });
        for (const { driver } of drivers) {
          watch.check();
          changeDriver(driver.key, { stage: "updating" });
          try {
            const detail = await updateDriver(caller.racks, driver, watch);
            changeDriver(driver.key, {
              stage: detail == null ? "done" : "left",
              detail,
            });
          } catch (error) {
            if (error instanceof Stop)
              changeDriver(driver.key, { stage: "stopped", detail: error.detail });
            throw errors.fromUnknown(error);
          }
        }
      });
      change({ stage: "done", step: undefined, drivers });
    } catch (error) {
      if (error instanceof Stop)
        change({
          stage: "stopped",
          stop: error.reason,
          detail: error.detail,
          drivers,
        });
      throw errors.fromUnknown(error);
    }
  };

  try {
    for (const [at, core] of progress.entries()) {
      watch.check();
      await updateAt(at, core);
    }
  } catch (error) {
    if (!(error instanceof Stop) && !(error instanceof Aborted))
      throw errors.fromUnknown(error);
  }
  return progress;
};

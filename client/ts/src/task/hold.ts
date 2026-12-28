// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, errors, primitive, timer, TimeSpan } from "@synnaxlabs/x";

import { DisconnectedError, SynnaxError } from "@/errors";
import { rack } from "@/rack";
import { resource } from "@/resource";
import type { status } from "@/status";
import type { Command, Key } from "@/task/types.gen";

/** The handlers that a {@link StatusOpener} calls. */
export interface StatusHandlers {
  /** Receives each status that the Core streams. The wait parses it for its replies. */
  onStatus: (status: unknown) => void;
  /** Receives the error that ends the statuses, after which no reply arrives. */
  onError: (error: Error) => void;
}

/**
 * Calls the handlers until the returned function runs. Once it resolves, each status
 * that the Core writes reaches onStatus, so no reply to a later command is lost.
 */
export type StatusOpener = (handlers: StatusHandlers) => Promise<destructor.Destructor>;

/**
 * Thrown by a start that waited for its Driver to start when a newer command for the
 * task replaced it. The start was not sent.
 */
export class StartSupersededError
  extends /* @__PURE__ */ SynnaxError.sub("task.start_superseded") {}

/** The longest time from the call of a start to its send. */
export const START_HOLD_LIMIT = TimeSpan.seconds(5);

// A Driver whose Core moved to another minor keeps its tasks running, so its status has
// no other mark, but it reads no command until it restarts.
const NEEDS_UPDATE_MESSAGE = "Driver needs an update";

/** @returns whether the Driver that wrote the status of a rack takes commands. */
export const takesCommands = ({ details, message }: rack.Status): boolean =>
  details.running && message !== NEEDS_UPDATE_MESSAGE;

/**
 * @returns whether the status is that of a rack whose Driver is starting. Such a Driver
 * loses each command.
 */
export const isStarting = ({ variant }: status.Status): boolean =>
  variant === "loading";

type CallCommand = Pick<Command, "key" | "task" | "type">;

/** Returns the rack of a task, or undefined when the client does not know it. */
export type RackOf = (task: Key) => rack.Key | undefined;

export interface StartHoldsConfig {
  openStatuses: StatusOpener;
  /** Returns the current statuses that the resources own. */
  retrieveOwned: (owners: resource.ID[]) => Promise<status.Status[]>;
  /** Shows that a start of the task waits, until the returned function runs. */
  show: (task: Key) => destructor.Destructor;
  /** Whether {@link StartHolds.onCommand} gets the commands that the Core streams. */
  isLive: () => boolean;
  /** Aborts once the client closes, which drops each held start. */
  closing?: AbortSignal;
  /** Starts the limit of a hold. Defaults to a timer on the system clock. */
  timer?: timer.Start;
  /** Returns the time since a fixed point, and never jumps. */
  now?: () => TimeSpan;
}

interface Start {
  /** The key of the command. */
  key: string;
  task: Key;
  rack: rack.Key;
  /** Why the start must not be sent, once that is so. */
  dropped?: Error;
  /** Runs once the start is dropped. */
  onDrop?: () => void;
  /** Stops showing that the start waits. */
  hide?: destructor.Destructor;
}

/**
 * Holds the start commands of a client while the Driver of their tasks starts, since
 * that Driver loses each command. A start is sent once or not at all.
 */
export class StartHolds {
  readonly cfg: Required<Omit<StartHoldsConfig, "closing">>;
  private readonly held = new Map<Key, Start>();
  // The commands of this client whose echo has not arrived.
  private readonly written = new Set<string>();

  constructor({
    closing,
    timer: startTimer = timer.start,
    now = () => TimeSpan.milliseconds(performance.now()),
    ...rest
  }: StartHoldsConfig) {
    this.cfg = { ...rest, timer: startTimer, now };
    closing?.addEventListener("abort", () => {
      const error = new DisconnectedError(
        "The client closed before the Driver started, so the start was not sent.",
      );
      [...this.held.values()].forEach((start) => this.drop(start, error));
    });
  }

  /**
   * Begins a call that sends the commands. Each one replaces a held start of its task.
   * @param timeout - Ends a hold when it is shorter than {@link START_HOLD_LIMIT}.
   */
  begin(commands: CallCommand[], rackOf: RackOf, timeout?: TimeSpan): StartCall {
    commands.forEach(({ task }) => this.supersede(task));
    // A later command of the call replaces a start too, so only the last command of a
    // task can wait.
    const last = new Map(commands.map((c) => [c.task, c]));
    const starts = [...last.values()].flatMap(({ key, task, type }): Start[] => {
      const r = rackOf(task);
      if (type !== "start" || r == null || primitive.isZero(r)) return [];
      return [{ key, task, rack: r }];
    });
    starts.forEach((start) => this.held.set(start.task, start));
    return new StartCall(this, starts, timeout);
  }

  /** Drops the held start of the task of a command that another client sent. */
  onCommand({ key, task }: Command): void {
    // An older command of this client can arrive during the hold of a newer start.
    if (!this.written.delete(key)) this.supersede(task);
  }

  /** Records that this client writes the commands, whose starts nothing drops now. */
  onWrite(commands: CallCommand[], starts: Start[]): void {
    if (this.cfg.isLive()) commands.forEach(({ key }) => this.written.add(key));
    starts.forEach((start) => this.release(start));
  }

  /** Lets go of a start, which nothing drops from then on. */
  release(start: Start): void {
    if (this.held.get(start.task) === start) this.held.delete(start.task);
  }

  private supersede(task: Key): void {
    const start = this.held.get(task);
    if (start == null) return;
    this.drop(
      start,
      new StartSupersededError(
        "A newer command for the task replaced the start, so the start was not sent.",
      ),
    );
  }

  private drop(start: Start, error: Error): void {
    this.held.delete(start.task);
    start.dropped = error;
    start.hide?.();
    start.onDrop?.();
  }
}

/** The starts of one call, from the call until they are sent or dropped. */
export class StartCall {
  private readonly holds: StartHolds;
  private starts: Start[];
  private readonly since: TimeSpan;
  private readonly limit: TimeSpan;

  constructor(
    holds: StartHolds,
    starts: Start[],
    timeout: TimeSpan = START_HOLD_LIMIT,
  ) {
    this.holds = holds;
    this.starts = starts;
    this.since = holds.cfg.now();
    this.limit = timeout.lessThan(START_HOLD_LIMIT) ? timeout : START_HOLD_LIMIT;
  }

  /** The time since the call. */
  get elapsed(): TimeSpan {
    return this.holds.cfg.now().sub(this.since);
  }

  /**
   * Finds the racks of the starts whose Driver is starting. Only the starts on these
   * racks can still be dropped, since a Driver that runs gets each command.
   */
  async findStarting(): Promise<rack.Key[]> {
    const racks = [...new Set(this.starts.map((s) => s.rack))];
    if (racks.length === 0) return [];
    const { retrieveOwned, show } = this.holds.cfg;
    const statuses = await retrieveOwned(racks.map((r) => rack.resourceID(r))).catch(
      (e: unknown) => {
        // The close of the client also fails the request, and says less.
        this.throwIfDropped();
        throw errors.fromUnknown(e);
      },
    );
    const owners = new Set(statuses.filter(isStarting).map(ownerOf));
    const starting = racks.filter((r) => owners.has(ownerKey(r)));
    this.starts
      .filter((s) => !starting.includes(s.rack))
      .forEach((s) => this.holds.release(s));
    this.starts = this.starts.filter((s) => starting.includes(s.rack));
    this.starts.forEach((s) => {
      if (s.dropped == null) s.hide = show(s.task);
    });
    return starting;
  }

  /** Returns the rack whose Driver the command waits for, if it waits. */
  waitsFor(command: CallCommand): rack.Key | undefined {
    return this.startOf(command)?.rack;
  }

  isDropped(command: CallCommand): boolean {
    return this.startOf(command)?.dropped != null;
  }

  /**
   * Waits until the Driver of the rack takes commands, or until each held start on the
   * rack is dropped.
   * @throws once the limit passes, or once the connection to the Core drops.
   */
  async untilRunning(key: rack.Key): Promise<void> {
    const { openStatuses, retrieveOwned, timer } = this.holds.cfg;
    const { promise, resolve, reject } = Promise.withResolvers<void>();
    const waiting = this.starts.filter((s) => s.rack === key);
    const onDrop = () => {
      if (waiting.every((s) => s.dropped != null)) resolve();
    };
    waiting.forEach((s) => {
      s.onDrop = onDrop;
    });
    onDrop();
    const left = this.limit.sub(this.elapsed);
    const expiry = timer(left.lessThan(TimeSpan.ZERO) ? TimeSpan.ZERO : left);
    void expiry.expired.then(() => reject(this.createLimitError()));
    const owner = ownerKey(key);
    const onStatus = (decoded: unknown): void => {
      const { data } = rack.statusZ.safeParse(decoded);
      if (data != null && ownerOf(data) === owner && takesCommands(data)) resolve();
    };
    const opening = openStatuses({ onStatus, onError: reject });
    // The Driver can start before the statuses open.
    const look = async (): Promise<void> => {
      await opening;
      (await retrieveOwned([rack.resourceID(key)])).forEach(onStatus);
    };
    look().catch((e: unknown) => reject(errors.fromUnknown(e)));
    try {
      await promise;
    } finally {
      expiry.cancel();
      opening.then(
        (close) => close(),
        () => {},
      );
    }
  }

  /**
   * Returns the commands without the dropped starts, for a write that follows at once.
   * @throws if the commands hold a start that waited past the limit.
   */
  take<C extends CallCommand>(commands: C[]): C[] {
    // The write can become ready late, for example on a slow connection.
    if (
      commands.some((c) => this.startOf(c) != null) &&
      this.elapsed.greaterThan(this.limit)
    )
      throw this.createLimitError();
    const taken = commands.filter((c) => !this.isDropped(c));
    this.holds.onWrite(
      taken,
      taken.flatMap((c) => this.startOf(c) ?? []),
    );
    return taken;
  }

  /** Leaves the shown wait of each written start for the status of its command. */
  onWritten(commands: CallCommand[]): void {
    commands.forEach((c) => {
      const start = this.startOf(c);
      if (start != null) start.hide = undefined;
    });
  }

  /** @throws if a start of the call was dropped. */
  throwIfDropped(): void {
    const dropped = this.starts.find((s) => s.dropped != null)?.dropped;
    if (dropped != null) throw dropped;
  }

  /** Ends the call. A start that was not sent no longer shows that it waits. */
  end(): void {
    this.starts.forEach((s) => {
      this.holds.release(s);
      if (s.dropped == null) s.hide?.();
    });
  }

  private createLimitError(): Error {
    return new Error(
      `The Driver did not start within ${this.limit.toString()}, so the start was not ` +
        "sent. Start the task again.",
    );
  }

  private startOf({ key }: CallCommand): Start | undefined {
    return this.starts.find((s) => s.key === key);
  }
}

const ownerKey = (key: rack.Key): string => resource.idToString(rack.resourceID(key));

const ownerOf = ({ owner }: Pick<status.Status, "owner">): string | null =>
  owner == null ? null : resource.idToString(owner);

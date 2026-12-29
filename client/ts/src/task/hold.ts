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
 * Thrown by a start that a newer command for the task replaced before it was sent. The
 * start was not sent.
 */
export class StartSupersededError
  extends /* @__PURE__ */ SynnaxError.sub("task.start_superseded") {}

/** The longest time from the call of a start to its send. */
const START_HOLD_LIMIT = TimeSpan.seconds(5);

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
  /** The number of the call that sends it. A later call has a higher one. */
  call: number;
  /** The rack whose Driver it can wait for, or undefined when it never waits. */
  rack: rack.Key | undefined;
  /** Whether it waits. Undefined until the status of the rack is known. */
  waits?: boolean;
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
  // Every start from its call until its write, whether or not it waits, so that a newer
  // command can drop it at any time before the write.
  private readonly unsent = new Set<Start>();
  // The commands of this client whose echo has not arrived.
  private readonly written = new Set<string>();
  private calls = 0;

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
      this.unsent.forEach((start) => {
        if (start.waits !== false) this.drop(start, error);
      });
    });
  }

  /**
   * Begins a call that sends the commands. A start or a stop replaces the earlier starts
   * of its task at once. Any other command replaces only a start that waits, and only
   * when it is written, since the call can still refuse it.
   * @param timeout - Ends a hold when it is shorter than 5 seconds.
   */
  begin(commands: CallCommand[], rackOf: RackOf, timeout?: TimeSpan): StartCall {
    commands.filter(replacesAtOnce).forEach(({ task }) => this.supersede(task));
    const call = ++this.calls;
    // Only the last command of a task can wait, since the ones after a start do not.
    const last = new Map(commands.map((c) => [c.task, c]));
    const starts = commands
      .filter(({ type }) => type === "start")
      .map((c): Start => {
        const { key, task } = c;
        const r = last.get(task) === c ? rackOf(task) : undefined;
        if (r == null || primitive.isZero(r))
          return { key, task, call, rack: undefined, waits: false };
        return { key, task, call, rack: r };
      });
    starts.forEach((start) => this.unsent.add(start));
    return new StartCall(this, call, starts, timeout);
  }

  /** Drops the held start of the task of a command that another client sent. */
  onCommand({ key, task }: Command): void {
    // An older command of this client can arrive during the hold of a newer start.
    if (!this.written.delete(key)) this.supersede(task, (s) => s.waits !== false);
  }

  /**
   * Records that a call writes the commands. They replace the held starts of earlier
   * calls, and nothing drops the starts of this call now.
   */
  onWrite(commands: CallCommand[], call: number, starts: Start[]): void {
    if (this.cfg.isLive()) commands.forEach(({ key }) => this.written.add(key));
    commands.forEach(({ task }) =>
      this.supersede(task, (s) => s.waits === true && s.call < call),
    );
    starts.forEach((start) => this.release(start));
  }

  /** Lets go of a start, which nothing drops from then on. */
  release(start: Start): void {
    this.unsent.delete(start);
  }

  private supersede(task: Key, applies: (start: Start) => boolean = () => true): void {
    this.unsent.forEach((start) => {
      if (start.task !== task || !applies(start)) return;
      this.drop(
        start,
        new StartSupersededError(
          "A newer command for the task replaced the start, so the start was not sent.",
        ),
      );
    });
  }

  private drop(start: Start, error: Error): void {
    this.release(start);
    start.dropped = error;
    start.hide?.();
    start.onDrop?.();
  }
}

/** The starts of one call, from the call until they are sent or dropped. */
export class StartCall {
  private readonly holds: StartHolds;
  private readonly call: number;
  private readonly starts: Start[];
  private readonly since: TimeSpan;
  private readonly limit: TimeSpan;

  constructor(
    holds: StartHolds,
    call: number,
    starts: Start[],
    timeout: TimeSpan = START_HOLD_LIMIT,
  ) {
    this.holds = holds;
    this.call = call;
    this.starts = starts;
    this.since = holds.cfg.now();
    this.limit = timeout.lessThan(START_HOLD_LIMIT) ? timeout : START_HOLD_LIMIT;
  }

  /** The time since the call. */
  get elapsed(): TimeSpan {
    return this.holds.cfg.now().sub(this.since);
  }

  /**
   * Finds the racks whose Driver is starting, and holds the starts on them. A start on
   * any other rack does not wait, but a newer command still drops it until its write.
   */
  async findStarting(): Promise<rack.Key[]> {
    const racks = [...new Set(this.starts.flatMap((s) => s.rack ?? []))];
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
    this.starts.forEach((s) => {
      s.waits = s.dropped == null && s.rack != null && owners.has(ownerKey(s.rack));
      if (s.waits) s.hide = show(s.task);
    });
    return racks.filter((r) => this.starts.some((s) => s.waits && s.rack === r));
  }

  /** Returns the rack whose Driver the command waits for, if it waits. */
  waitsFor(command: CallCommand): rack.Key | undefined {
    const start = this.startOf(command);
    return start?.waits ? start.rack : undefined;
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
    const waiting = this.starts.filter((s) => s.waits && s.rack === key);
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
    const taken = commands.filter((c) => !this.isDropped(c));
    const starts = taken.flatMap((c) => this.startOf(c) ?? []);
    // The write can become ready late, for example on a slow connection.
    if (starts.some((s) => s.waits) && this.elapsed.greaterThan(this.limit))
      throw this.createLimitError();
    this.holds.onWrite(taken, this.call, starts);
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

// A held start must not outlive a stop, even one that the call refuses. A newer start
// takes the hold over, so the Driver gets one start.
const replacesAtOnce = ({ type }: CallCommand): boolean =>
  type === "start" || type === "stop";

const ownerKey = (key: rack.Key): string => resource.idToString(rack.resourceID(key));

const ownerOf = ({ owner }: Pick<status.Status, "owner">): string | null =>
  owner == null ? null : resource.idToString(owner);

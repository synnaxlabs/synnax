// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Instrumentation } from "@synnaxlabs/alamos";
import {
  channel,
  control,
  DisconnectedError,
  framer,
  NotFoundError,
  SessionEndedError,
  status as cstatus,
  type Synnax,
  UnauthorizedError,
  ValidationError,
} from "@synnaxlabs/client";
import { EOF, StreamClosed, Unreachable } from "@synnaxlabs/freighter";
import type { theme } from "@synnaxlabs/lyra/theme";
import {
  array,
  type breaker,
  control as xcontrol,
  deep,
  type destructor,
  errors,
  id,
  observe,
  sync,
  TimeSpan,
  TimeStamp,
  unit,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { telem } from "@/telem/aether";

export const statusZ = z.enum(["acquired", "released", "overridden", "failed"]);
export type Status = z.infer<typeof statusZ>;

export const rightsZ = z.object({
  granted: channel.keyZ.array(),
  denied: channel.keyZ.array(),
});
export interface Rights extends z.infer<typeof rightsZ> {}

export const controllerStateZ = z.object({
  name: z.string(),
  authority: z.number().default(0),
  // What the controller commands for, such as a schematic.
  source: xcontrol.referenceZ.optional(),
  status: statusZ.optional(),
  needsControlOf: channel.keyZ.array().default([]),
  // Which channels of needsControlOf the user may write. The Core refuses a whole
  // writer for one denied channel, so the controller opens none on it. A channel in
  // neither list has no answer yet, and a request for it waits. Absent leaves each
  // answer to the Core.
  rights: rightsZ.optional(),
  // Bars the controller from writing or taking control on its own. It gives up any
  // control it holds. An explicit acquire is still honored, so a caller that sets this
  // owns what taking control means for its own state.
  disabled: z.boolean().default(false),
});

const takeZ = z.object({
  channels: channel.keyZ.array(),
  /** Takes control that no other writer can take back. */
  absolute: z.boolean().default(false),
});
export interface Take extends z.input<typeof takeZ> {}

/** The highest authority of a take that is not absolute. */
const MAX_TAKE_AUTHORITY = control.ABSOLUTE_AUTHORITY - 1;

// What a status says when a request fails, in the words of what a person asked for.
const ACQUIRE_FAILED = "Failed to acquire control";
const RELEASE_FAILED = "Failed to release control";
const TAKE_FAILED = "Failed to take control";
const RETURN_FAILED = "Failed to return control";
const HOLD_END_FAILED = "Off command not sent";

/** How a wait for the rights of the user ended. */
type WaitEnd = "done" | "released" | "late";

/** Why a command that a release of control overtook fails. */
const RELEASED =
  "Control was released before the command was sent. To take control again, send the command again.";

/** Why a request to take control that a release ended fails. */
const TAKE_RELEASED =
  "Control was released before the Core said what your role can write.";

/** Why a request for a channel that the user may not write fails. */
export const DENIED =
  "Your role cannot write to this channel. Ask an admin for access.";

export const controllerMethodsZ = {
  acquire: z.function({ input: z.tuple([]), output: z.void() }),
  release: z.function({ input: z.tuple([]), output: z.void() }),
  takeChannels: z.function({ input: z.tuple([takeZ]), output: z.void() }),
  returnChannels: z.function({
    input: z.tuple([z.number().array()]),
    output: z.void(),
  }),
};

/**
 * Opens the writer a {@link Controller} commands through. The client is an argument
 * rather than a binding because a Controller resolves its own only after construction.
 */
export type OpenWriter = (
  client: Synnax,
  config: framer.WriterConfig,
) => Promise<framer.Writer>;

const defaultOpenWriter: OpenWriter = async (client, config) =>
  await client.openWriter(config);

/**
 * How long a command can wait to be sent. A device can have changed since, so an older
 * command is dropped, as the Driver does with one that its hardware does not take.
 */
const MAX_COMMAND_AGE = TimeSpan.seconds(5);

/** Starts to time a wait. The function it returns gives the time since the start. */
export type StartWait = () => () => TimeSpan;

/**
 * Takes the longer of two clocks: the monotonic one can stop while the computer sleeps,
 * and the wall clock can be set back.
 */
const defaultStartWait: StartWait = () => {
  const wall = TimeStamp.now();
  const monotonic = performance.now();
  return () => {
    // Not TimeStamp.span, which has no sign: a clock set back would age a new command.
    const onWall = new TimeSpan(TimeStamp.now().valueOf() - wall.valueOf());
    return TimeSpan.milliseconds(
      Math.max(performance.now() - monotonic, onWall.milliseconds),
    );
  };
};

export interface CommandOptions {
  /**
   * The unit of the values. Empty, or text that names no unit, writes them as they are.
   */
  units?: string;
  /** Sends the command however long it waited, until the Core confirms it. */
  anyAge?: boolean;
}

/** The end of a hold that the Core did not take yet. */
interface HoldEnd {
  /** Why it is not to be sent any more. */
  outcome?: "replaced" | "released";
  /** Ends the wait for the next try. */
  readonly wake: sync.Notifier;
}

const isConnected = (client: Synnax | null): boolean => {
  const variant = client?.connection.status.variant;
  return variant === "success" || variant === "warning";
};

const CONTEXT_KEY = aether.createContextKey<Controller>("control-controller");

interface InternalState {
  client: Synnax | null;
  instrumentation: Instrumentation;
  addStatus: status.Adder;
  runAsync: status.ErrorHandler;
  theme: theme.Theme;
  telemCtx: telem.Context;
}

interface AetherControllerTelem extends telem.Telem {
  /** The channel it writes. Zero is no channel. */
  readonly channel: channel.Key;
}

/**
 * @summary Acquires control over a set of channels by opening a writer to a Synnax
 * cluster, and then acts as a factory for telemetry that can be used to send commands
 * to that writer.
 */
export class Controller
  extends aether.Composite<
    typeof controllerStateZ,
    InternalState,
    aether.Component,
    typeof controllerMethodsZ
  >
  implements telem.Factory, aether.HandlersFromSchema<typeof controllerMethodsZ>
{
  static readonly TYPE = "Controller";
  static readonly METHODS = controllerMethodsZ;

  override schema = controllerStateZ;
  override methods = controllerMethodsZ;

  private readonly registry = new Set<AetherControllerTelem>();
  private needsScheduled = false;
  private readonly openWriter: OpenWriter;
  private readonly startWait: StartWait;
  private readonly retry?: breaker.Config;
  private writer?: framer.Writer;
  /**
   * The key of the control subject of the newest writer. It outlives the writer, whose
   * release can reach the control state later.
   */
  private subjectKey?: string;
  /**
   * The unit of each channel that the writer opened in. A corrected label changes the
   * text of a unit, and never its key.
   */
  private unitKeys = new Map<channel.Key, channel.UnitKey>();
  /** Why the last writer ended with no release. Its status is already shown. */
  private lostErr?: Error;
  /**
   * Changes with each release, and is null while a release closes the writer. A
   * command opens a writer only while it is the same, so it never undoes a release.
   */
  private tenure: symbol | null = Symbol("tenure");
  /** Why the last try to open a writer failed. */
  private openErr?: unknown;
  private acquirePromise?: Promise<void>;
  /** Set while an acquisition the user asked for is in flight. The disabled bar does
   * not apply to it: taking control is what clears the bar. */
  private acquireExplicit = false;
  /** Set while a caller that shows no status of its own waits for the acquisition. */
  private acquireReports = false;
  /**
   * The authority this controller wants on each channel that differs from
   * {@link defaultAuthority}. Each writer opens with it, so a lost connection takes
   * back only what the controller held.
   */
  private readonly wanted = new Map<channel.Key, control.Authority>();
  /** Set while the controller holds only the channels it took one by one. */
  private partial = false;
  /**
   * Orders the acquires, takes, returns, and releases, as each one reads the writer and
   * the wanted authorities and then waits on the Core.
   */
  private readonly requests = sync.createMutex({});
  /** The commands not sent yet. A release waits for them, as it closes the writer. */
  private readonly commands = new Set<Promise<void>>();
  /** The newest end of a hold on each channel, until the Core takes it. */
  private readonly holdEnds = new Map<channel.Key, HoldEnd>();
  /** Notifies when {@link holds} or {@link authorityOf} can give another answer. */
  private readonly holdsObs = new observe.Observer<void>();
  /** Notifies when the rights can have changed. */
  private readonly rightsObs = new observe.Observer<void>();
  /** How many releases of all control are not done yet. */
  private releases = 0;
  /** Notifies of the released channels, or with null when all control goes. */
  private readonly releasesObs = new observe.Observer<channel.Key[] | null>();
  /** Failed channel lookups share one status, so a burst of failures shows once. */
  private readonly lookupStatusKey = id.create();

  constructor(
    props: aether.ComponentConstructorProps,
    openWriter: OpenWriter = defaultOpenWriter,
    startWait: StartWait = defaultStartWait,
    retry?: breaker.Config,
  ) {
    super(props);
    this.openWriter = openWriter;
    this.startWait = startWait;
    this.retry = retry;
  }

  /**
   * Grabs the controller around the caller from the current Aether context.
   *
   * @throws {Error} if there is none.
   */
  static use(ctx: aether.Context): Controller {
    return ctx.get(CONTEXT_KEY);
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    ctx.set(CONTEXT_KEY, this);
    i.instrumentation = alamos.useInstrumentation(ctx);
    i.addStatus = status.useAdder(ctx);
    i.runAsync = status.useErrorHandler(ctx);
    i.telemCtx = telem.useChildContext(ctx, this, i.telemCtx);
    i.client = synnax.use(ctx);
    this.rightsObs.notify();
    if (!this.state.disabled) return;
    if (this.state.status === "acquired") this.release();
    else this.finishHoldEnds("released");
  }

  /** The cluster this controller is bound to, or null while disconnected. */
  get client(): Synnax | null {
    return this.internal.client;
  }

  override afterDelete(): void {
    this.rightsObs.notify();
    this.release();
  }

  /**
   * @returns true when the subject is the writer of this controller. The control state
   * can name a new writer before the reply to its open brings its key, so while one
   * opens, any subject with the source of this controller counts.
   */
  holds({ key, source }: control.Subject): boolean {
    if (key === this.subjectKey) return true;
    if (this.acquirePromise == null || source == null) return false;
    return deep.equal(source, this.state.source);
  }

  /**
   * Calls the handler when {@link holds} or {@link authorityOf} can give another
   * answer.
   */
  onHoldsChange(handler: () => void): destructor.Destructor {
    return this.holdsObs.onChange(handler);
  }

  /**
   * Collects the channels the registered telemetry writes. A channel deleted from the
   * Core is left out, so one stale symbol does not block control of the rest.
   * @returns The errors for the channels that no longer exist.
   */
  private async doUpdateNeedsControlOf(): Promise<Error[]> {
    const { client } = this.internal;
    if (client == null) return [];

    const asked = this.commanded();
    const chans = await client.channels.retrieve(Array.from(asked));
    const found = new Set(chans.map(({ key }) => key));
    const missing: Error[] = [];
    for (const key of asked) {
      if (found.has(key)) continue;
      try {
        await client.channels.retrieve(key);
        found.add(key);
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
        missing.push(errors.fromUnknown(e));
      }
    }
    // Telemetry can come and go during the lookup. A channel that this pass did not ask
    // for keeps the answer of the pass that did.
    const known = new Set(this.state.needsControlOf);
    const nextKeys = Array.from(this.commanded()).filter((key) =>
      (asked.has(key) ? found : known).has(key),
    );
    if (!array.equalUnordered(this.state.needsControlOf, nextKeys))
      this.setState((p) => ({ ...p, needsControlOf: nextKeys }));
    return missing;
  }

  /** The channels that the registered telemetry writes, each once. */
  private commanded(): Set<channel.Key> {
    const keys = new Set(Array.from(this.registry, (t) => t.channel));
    keys.delete(0);
    return keys;
  }

  /** The channels that a writer of this controller opens on. */
  private get writable(): channel.Key[] {
    return this.state.needsControlOf.filter((key) => !this.isDenied(key));
  }

  private isDenied(key: channel.Key): boolean {
    return this.state.rights?.denied.includes(key) === true;
  }

  /**
   * @returns whether the view still has to answer if the user may write the channels.
   * No answer comes for a channel that the controller does not need, or after it is
   * deleted.
   */
  private lacksRights(keys: channel.Key[]): boolean {
    const { rights, needsControlOf } = this.state;
    if (rights == null || this.deleted) return false;
    return keys.some(
      (key) =>
        needsControlOf.includes(key) &&
        !rights.granted.includes(key) &&
        !rights.denied.includes(key),
    );
  }

  private async awaitRights(keys: channel.Key[]): Promise<void> {
    if (!this.lacksRights(keys)) return;
    await new Promise<void>((resolve) => {
      const stop = this.rightsObs.onChange(() => {
        if (this.lacksRights(keys)) return;
        stop();
        resolve();
      });
    });
  }

  /**
   * Waits for the work, but not past a release of all control.
   * @param key - A channel whose own release ends the wait too.
   * @param limit - The longest wait.
   */
  private async untilReleased(
    work: Promise<void>,
    { key, limit }: { key?: channel.Key; limit?: TimeSpan } = {},
  ): Promise<WaitEnd> {
    let timeout: ReturnType<typeof setTimeout> | undefined;
    let stop: destructor.Destructor | undefined;
    const end = new Promise<WaitEnd>((resolve) => {
      if (this.releases > 0) resolve("released");
      stop = this.releasesObs.onChange((keys) => {
        if (keys == null || (key != null && keys.includes(key))) resolve("released");
      });
      if (limit != null)
        timeout = setTimeout(() => resolve("late"), limit.milliseconds);
    });
    try {
      return await Promise.race([end, work.then<WaitEnd>(() => "done")]);
    } finally {
      stop?.();
      clearTimeout(timeout);
    }
  }

  /** Waits for the rights to take control of the channels, until a release ends it. */
  private async awaitRightsToTake(keys: channel.Key[]): Promise<void> {
    if (!this.lacksRights(keys)) return;
    if ((await this.untilReleased(this.awaitRights(keys))) === "released")
      throw new ValidationError(TAKE_RELEASED);
  }

  /**
   * Waits for the right to command the channel.
   * @param limit - The longest wait.
   * @throws {ValidationError} if the user may not write the channel.
   */
  private async awaitRightToCommand(
    key: channel.Key,
    limit?: TimeSpan,
  ): Promise<WaitEnd> {
    if (this.state.disabled) return "done";
    // A command that opens the writer opens it on every channel.
    const needed = (): channel.Key[] =>
      this.writer == null ? [key, ...this.state.needsControlOf] : [key];
    // A command can come before the lookup that asks the view for the right.
    const isAsked =
      this.state.rights == null || this.state.needsControlOf.includes(key);
    let end: WaitEnd = "done";
    // A release waits for a command that needs no answer, so that one never waits here.
    if (!isAsked || this.lacksRights(needed())) {
      const answer = async (): Promise<void> => {
        if (!isAsked) await this.doUpdateNeedsControlOf();
        await this.awaitRights(needed());
      };
      end = await this.untilReleased(answer(), { key, limit });
    }
    if (end === "done" && this.isDenied(key)) throw new ValidationError(DENIED);
    return end;
  }

  /** Takes every channel that no writer holds with more authority. */
  acquire(): void {
    // Holds for a writer that opens now, ahead of this request.
    this.acquireExplicit = true;
    this.internal.runAsync(() => this.request(() => this.doAcquireAll()), {
      message: ACQUIRE_FAILED,
      name: this.state.name,
    });
  }

  release(): void {
    this.finishHoldEnds("released");
    this.internal.runAsync(
      () => this.whileReleasing(() => this.request(() => this.doRelease())),
      {
        message: RELEASE_FAILED,
        name: this.state.name,
      },
    );
  }

  /**
   * Takes control of some channels, one step above their holder. It takes nothing when
   * the holder has absolute control.
   */
  takeChannels(take: Take): void {
    this.internal.runAsync(
      () => this.request(() => this.doTakeChannels(takeZ.parse(take))),
      { message: TAKE_FAILED, name: this.state.name },
    );
  }

  /** Returns control of some channels, and closes the writer with the last one. */
  returnChannels(channels: channel.Key[]): void {
    this.finishHoldEnds("released", channels);
    this.releasesObs.notify(channels);
    this.internal.runAsync(() => this.request(() => this.doReturnChannels(channels)), {
      message: RETURN_FAILED,
      name: this.state.name,
    });
  }

  /** Ends each wait for rights before and during a release, so none holds it up. */
  private async whileReleasing(fn: () => Promise<void>): Promise<void> {
    this.releases++;
    this.releasesObs.notify(null);
    try {
      await fn();
    } finally {
      this.releases--;
    }
  }

  /** Carries out what a person asks for after all they asked for before. */
  private async request(fn: () => Promise<void>): Promise<void> {
    try {
      await this.requests.runExclusive(fn);
    } finally {
      this.holdsObs.notify();
    }
  }

  private wantAll(): void {
    this.wanted.clear();
    this.partial = false;
  }

  private get defaultAuthority(): control.Authority {
    return this.partial ? control.ZERO_AUTHORITY : this.state.authority;
  }

  /** @returns the authority that this controller commands the channel with. */
  authorityOf(key: channel.Key): control.Authority {
    return this.wanted.get(key) ?? this.defaultAuthority;
  }

  /** The holders of the channels other than this controller. */
  private async othersOn(
    client: Synnax,
    channels: channel.Key[],
  ): Promise<control.KeyedState[]> {
    const states = await client.control.retrieve(channels);
    return states.filter(
      ({ subject, authority }) =>
        !this.holds(subject) && authority > control.ZERO_AUTHORITY,
    );
  }

  private async doAcquireAll(): Promise<void> {
    // A writer that is open, or that opens now, can have less authority.
    const widens = this.writer != null || this.acquirePromise != null;
    const before = new Map(this.wanted);
    const wasPartial = this.partial;
    this.wantAll();
    // The end of an earlier request can have cleared it.
    this.acquireExplicit = this.writer == null;
    if (this.writer == null) await this.doAcquire();
    if (!widens || this.writer == null) return;
    try {
      await this.setAuthority(this.writable, this.state.authority);
    } catch (err) {
      this.restore(before, wasPartial);
      throw errors.fromUnknown(err);
    }
  }

  private async doTakeChannels({
    channels,
    absolute,
  }: z.infer<typeof takeZ>): Promise<void> {
    const { client } = this.internal;
    if (client == null) throw new DisconnectedError("No Core connected");
    if (this.state.disabled) return;
    if (this.acquirePromise != null) await this.acquirePromise;
    const existing = await existingKeys(client, channels);
    await this.awaitRightsToTake(existing);
    const keys = existing.filter((key) => !this.isDenied(key));
    if (keys.length === 0) throw new ValidationError(DENIED);
    const [top] = (await this.othersOn(client, keys)).sort(
      (a, b) => b.authority - a.authority,
    );
    const held = top?.authority ?? control.ZERO_AUTHORITY;
    const authority = absolute
      ? control.ABSOLUTE_AUTHORITY
      : Math.min(Math.max(this.state.authority, held + 1), MAX_TAKE_AUTHORITY);
    // On equal authority the Core keeps the writer that opened first, which can be this
    // one, so the Core alone does not protect a holder with absolute control.
    if (authority <= held)
      throw new ValidationError(
        held === control.ABSOLUTE_AUTHORITY
          ? `${top.subject.name} has absolute control, which can't be taken.`
          : `${top.subject.name} has control that only absolute control can take.`,
      );
    // A command can start to open a writer during the lookups above.
    if (this.acquirePromise != null) await this.acquirePromise;
    const before = new Map(this.wanted);
    const wasPartial = this.partial;
    const opens = this.writer == null;
    if (opens) {
      this.wanted.clear();
      this.partial = true;
    }
    keys.forEach((key) => this.wanted.set(key, authority));
    try {
      if (opens) await this.doAcquire(TAKE_FAILED);
      else await this.setAuthority(keys, authority, TAKE_FAILED);
      if (this.writer != null) return;
    } catch (err) {
      this.restore(before, wasPartial);
      throw errors.fromUnknown(err);
    }
    // The acquire already reported why no writer opened.
    this.restore(before, wasPartial);
  }

  private restore(wanted: Map<channel.Key, control.Authority>, partial: boolean): void {
    this.wanted.clear();
    wanted.forEach((authority, key) => this.wanted.set(key, authority));
    this.partial = partial;
  }

  private async doReturnChannels(channels: channel.Key[]): Promise<void> {
    if (this.acquirePromise != null) await this.acquirePromise;
    // With no writer, this controller holds no control.
    if (this.writer == null) return;
    const before = channels.map((key) => [key, this.authorityOf(key)] as const);
    channels.forEach((key) => this.wanted.set(key, control.ZERO_AUTHORITY));
    const holdsNone = this.writable.every(
      (key) => this.authorityOf(key) === control.ZERO_AUTHORITY,
    );
    if (holdsNone)
      return await this.whileReleasing(() => this.doRelease(RETURN_FAILED));
    try {
      await this.setAuthority(channels, control.ZERO_AUTHORITY, RETURN_FAILED);
    } catch (err) {
      // The Core still gives the channels to the writer.
      before.forEach(([key, authority]) => this.wanted.set(key, authority));
      throw errors.fromUnknown(err);
    }
  }

  /**
   * Writes values to a channel, and takes the channel back first if it is free. Drops
   * the values with a status when they waited too long, such as for a lost connection.
   *
   * With `anyAge`, it tries again until the Core takes or refuses the values, a newer
   * command to the channel replaces them, or control is released. It throws only for
   * the first try. After that, a status says how the command ended.
   * @throws ValidationError when the values do not convert to the unit of the writer,
   * or when control is released before they are sent.
   * @throws UnauthorizedError when another writer takes control before they are resent,
   * or, with `anyAge`, has control when they are sent.
   */
  async command(
    key: channel.Key,
    values: CommandValue[],
    { units = "", anyAge = false }: CommandOptions = {},
  ): Promise<void> {
    const waited = this.startWait();
    this.finishHoldEnds("replaced", [key]);
    let dropped = false;
    let sent = false;
    let used: framer.Writer | undefined;
    let tries = 0;
    const end: HoldEnd | undefined =
      anyAge && !this.state.disabled ? { wake: new sync.Notifier() } : undefined;
    const dropOld = (): boolean => {
      dropped = !anyAge && waited().greaterThan(MAX_COMMAND_AGE);
      return dropped;
    };
    const write = async (): Promise<void> => {
      // The first try goes ahead of each newer command. A later one would not.
      const late = tries++ > 0;
      const { writer } = this;
      if (writer == null || dropOld()) return;
      const converted = await this.convert(key, values, units);
      // The conversion can wait for the Core too.
      if (dropOld() || (late && end?.outcome != null)) return;
      // A commit answers for each write since the last one, so this one takes the
      // refusals of earlier commands. Its own failure also fails the write.
      if (end != null) writer.commitResult().catch(() => {});
      await writer.write(key, converted);
      used = writer;
      sent = true;
    };
    const { tenure } = this;
    const attempt = async (quiet: boolean = false): Promise<boolean> => {
      sent = false;
      const command = this.awaitRightToCommand(
        key,
        anyAge ? undefined : MAX_COMMAND_AGE,
      ).then(async (right) => {
        if (right === "released") throw new ValidationError(RELEASED);
        dropped = right === "late";
        if (dropped || dropOld()) return;
        await this.claim(key, tenure);
        const resent = await this.withRetry(write, { tenure, quiet });
        if (!sent || (!resent && end == null)) return;
        await this.confirm(used);
      });
      this.commands.add(command);
      try {
        await command;
      } catch (err) {
        // The end of the writer that showed this error did not refuse the command.
        const refused = err !== this.lostErr && Controller.isRefused(err);
        if (end == null || refused) throw errors.fromUnknown(err);
        sent = false;
      } finally {
        this.commands.delete(command);
      }
      return sent;
    };
    if (end == null) {
      await attempt();
      if (dropped) await this.reportDropped(key);
      return;
    }
    this.holdEnds.set(key, end);
    try {
      if ((await attempt()) || framer.retry.isDefinitive(this.openErr)) return;
      // A newer command that replaced it shows its own result.
      if (end.outcome !== "replaced") await this.retryHoldEnd(key, end, attempt);
    } finally {
      if (this.holdEnds.get(key) === end) this.holdEnds.delete(key);
    }
  }

  /**
   * Tries to send the end of a hold until the Core takes or refuses it. A newer command
   * to the channel or a release of control ends the tries.
   */
  private async retryHoldEnd(
    key: channel.Key,
    end: HoldEnd,
    attempt: (quiet: boolean) => Promise<boolean>,
  ): Promise<void> {
    const channelName = await this.nameOf(key);
    const statusKey = id.create();
    const report = (status: cstatus.Crude): void =>
      this.internal.addStatus({ ...status, key: statusKey, name: this.state.name });
    if (end.outcome == null)
      report({
        variant: "warning",
        message: HOLD_END_FAILED,
        description: `The off command to ${channelName} waits for the Core, so the output can still be on. It is sent when the Core is back.`,
      });
    const retries = framer.retry.createBreaker(end.wake, this.retry);
    while (end.outcome == null) {
      const { client } = this.internal;
      let connected = isConnected(client);
      // Only a new connection wakes it, as a failed try can change the status too.
      const stop = client?.connection.onChange(() => {
        const wasConnected = connected;
        connected = isConnected(client);
        if (wasConnected || !connected) return;
        retries.reset();
        end.wake.notify();
      });
      await retries.wait();
      stop?.();
      if (end.outcome != null || !isConnected(this.internal.client)) continue;
      try {
        if (await attempt(true))
          return report({
            variant: "success",
            message: "Off command sent",
            description: `The off command to ${channelName} was sent late.`,
          });
        if (framer.retry.isDefinitive(this.openErr))
          throw errors.fromUnknown(this.openErr);
      } catch (err) {
        // A release of control during the try has a status of its own.
        if (end.outcome == null)
          return report(cstatus.fromException(err, HOLD_END_FAILED));
      }
    }
    if (end.outcome === "replaced")
      report({
        variant: "info",
        message: "Off command replaced",
        description: `A newer command to ${channelName} replaced it.`,
      });
    else
      report({
        variant: "error",
        message: HOLD_END_FAILED,
        description: `Control was returned before the off command to ${channelName} was sent, so the output can still be on. Check the state of the device.`,
      });
  }

  /** Ends the tries to send the ends of holds, on every channel by default. */
  private finishHoldEnds(
    outcome: HoldEnd["outcome"],
    channels: channel.Key[] = Array.from(this.holdEnds.keys()),
  ): void {
    for (const key of channels) {
      const end = this.holdEnds.get(key);
      if (end == null) continue;
      end.outcome = outcome;
      end.wake.notify();
      this.holdEnds.delete(key);
    }
  }

  private async nameOf(key: channel.Key): Promise<string> {
    try {
      const ch = await this.internal.client?.channels.retrieve(key);
      return ch?.name ?? key.toString();
    } catch {
      // The link can drop again here. The key still names the channel.
      return key.toString();
    }
  }

  private async reportDropped(key: channel.Key): Promise<void> {
    this.internal.addStatus({
      variant: "error",
      name: this.state.name,
      message: "Command not sent",
      description: `The command to ${await this.nameOf(key)} waited more than ${MAX_COMMAND_AGE.seconds} seconds for the Core, so it was dropped. Check the state of the device, then send the command again.`,
    });
  }

  /**
   * Takes back a channel this controller gave up, before a command to it, unless
   * another writer holds it now.
   */
  private async claim(key: channel.Key, tenure: symbol | null): Promise<void> {
    const { client } = this.internal;
    if (client == null || this.writer == null) return;
    if (this.authorityOf(key) >= this.state.authority) return;
    if ((await this.othersOn(client, [key])).length > 0) return;
    this.checkTenure(tenure);
    this.wanted.set(key, this.state.authority);
    await this.setAuthority([key], this.state.authority);
  }

  /** Converts values to the unit that the writer writes the channel in. */
  private async convert(
    key: channel.Key,
    values: CommandValue[],
    units: string,
  ): Promise<CommandValue[]> {
    const { client } = this.internal;
    if (client == null || units === "") return values;
    const ch = await client.channels.retrieve(key);
    if (!unit.measures(ch.dataType)) return values;
    const named = ch.units?.[this.unitKeys.get(key) ?? ch.unitKey] ?? "";
    const written = named === "" ? ch.unit : named;
    if (unit.show(written, units).mismatched)
      throw new ValidationError(
        `${ch.name} takes ${written}, and ${units} does not convert to it. ` +
          "Pick another unit for the control.",
      );
    const { conversion } = unit.show(units, written);
    // The writer opened while the channel had no unit, so each reader takes its numbers
    // as they are. That is right only while the channel has had one unit.
    const isOnlyUnit = Object.values(ch.units ?? {}).filter(Boolean).length === 1;
    if (named !== written && (conversion != null || !isOnlyUnit))
      throw new framer.WriterClosedError();
    if (conversion == null) return values;
    return values.map((value) => {
      const converted = conversion.value(Number(value));
      return ch.dataType.isInteger ? Math.round(converted) : converted;
    });
  }

  /** Many symbols mount at once, so their channels are looked up once. */
  private updateNeedsControlOf(): void {
    if (this.needsScheduled) return;
    this.needsScheduled = true;
    queueMicrotask(() => {
      this.needsScheduled = false;
      void this.doUpdateNeedsControlOf().catch((err: unknown) => {
        // A closing schematic removes its symbols before the controller, so their
        // lookups fail after the operator has left it.
        if (this.deleted) return;
        this.internal.addStatus({
          ...cstatus.fromException(err, {
            message: "Failed to retrieve the channels to control",
            name: this.state.name,
          }),
          key: this.lookupStatusKey,
        });
      });
    });
  }

  /** Opens a writer. A failure shows a status with the message, and throws nothing. */
  private async doAcquire(
    message: string = ACQUIRE_FAILED,
    quiet: boolean = false,
  ): Promise<void> {
    if (!quiet) this.acquireReports = true;
    if (this.acquirePromise != null) return await this.acquirePromise;
    this.acquirePromise = this.doAcquireImpl(message);
    try {
      await this.acquirePromise;
    } finally {
      this.acquirePromise = undefined;
      this.acquireExplicit = false;
      this.acquireReports = false;
      this.holdsObs.notify();
    }
  }

  private async doAcquireImpl(message: string): Promise<void> {
    this.openErr = undefined;
    const { client, addStatus } = this.internal;
    const { name } = this.state;
    if (client == null)
      return addStatus({
        variant: "warning",
        name,
        message,
        description: "No Core is connected.",
      });

    try {
      const missing = await this.doUpdateNeedsControlOf();
      if (missing.length > 0)
        addStatus({
          variant: "warning",
          name,
          message: "Skipped deleted channels",
          description: [
            "Some symbols use channels that no longer exist.",
            ...missing.map((e) => e.message),
          ].join("\n"),
        });
      await this.awaitRightsToTake(this.state.needsControlOf);
      const { writable } = this;
      if (writable.length === 0 && this.state.needsControlOf.length > 0)
        throw new ValidationError(DENIED);
      if (writable.length === 0) {
        const description = "No symbols control any channels.";
        this.openErr = new ValidationError(description);
        if (this.acquireReports)
          addStatus({ variant: "warning", name, message, description });
        return;
      }

      // Each command arrives alone, so each channel has times of its own. The Core
      // refuses a kind of time on a writer with no stored data channel.
      const channels = await client.channels.retrieve(writable);
      const timeGroups = channels.filter((c) => !c.virtual).map((c) => [c.key]);
      // A writer that names its unit keeps it when the unit of the channel changes.
      const units = Object.fromEntries(
        channels
          .filter((c) => c.unit !== "" && unit.measures(c.dataType))
          .map((c) => [c.key, c.unit]),
      );
      const writer = await this.openWriter(client, {
        channels: writable,
        controlSubject: { name: this.state.name, source: this.state.source },
        authorities: writable.map((key) => this.authorityOf(key)),
        units,
        ...(timeGroups.length > 0 && { timeGroups, arrivalTimed: true }),
      });
      this.writer = writer;
      this.subjectKey = writer.subjectKey;
      this.unitKeys = new Map(channels.map((c) => [c.key, c.unitKey]));
      // disabled can turn on while the writer opens. afterUpdate cannot catch that,
      // because the status is not acquired yet.
      if (!this.acquireExplicit && this.state.disabled)
        return await this.closeAndRelease();
      this.setState((p) => ({ ...p, status: "acquired" }));
      writer.onEnd((err) => this.handleEnd(writer, err));
    } catch (err) {
      this.openErr = err;
      this.setState((p) => ({ ...p, status: "failed" }));
      if (this.acquireReports) addStatus(cstatus.fromException(err, { message, name }));
    }
  }

  /** Drops a writer that ended with no release. The next command opens a new one. */
  private handleEnd(writer: framer.Writer, err: Error): void {
    if (this.writer !== writer) return;
    this.writer = undefined;
    this.setState((p) => ({ ...p, status: "failed" }));
    // The Console already shows a lost connection and an ended session.
    if (Controller.isWriterEnded(err) || SessionEndedError.matches(err)) return;
    this.lostErr = err;
    this.internal.addStatus(
      cstatus.fromException(err, { message: "Lost control", name: this.state.name }),
    );
  }

  private async doRelease(message?: string): Promise<void> {
    await Promise.allSettled(this.commands);
    // A writer still opening would otherwise outlive the release. A command can start
    // to open another one during the wait.
    while (this.acquirePromise != null) await this.acquirePromise;
    await this.closeAndRelease(message);
  }

  private async closeAndRelease(message: string = RELEASE_FAILED): Promise<void> {
    this.tenure = null;
    try {
      await this.writer?.close();
    } catch (err) {
      // The Core frees a writer's control when its session or its connection ends.
      if (SessionEndedError.matches(err) || Controller.isConnectionLost(err)) return;
      this.internal.addStatus(
        cstatus.fromException(err, { message, name: this.state.name }),
      );
    } finally {
      this.wantAll();
      this.setState((p) => ({ ...p, status: "released" }));
      this.writer = undefined;
      this.tenure = Symbol("tenure");
    }
  }

  private static isConnectionLost(e: unknown): boolean {
    return StreamClosed.matches(e) || Unreachable.matches(e);
  }

  /** @returns true when the writer ended, and the Core did not refuse the request. */
  private static isWriterEnded(e: unknown): boolean {
    return (
      Controller.isConnectionLost(e) ||
      EOF.matches(e) ||
      framer.WriterClosedError.matches(e)
    );
  }

  /** @returns true when the Core would refuse the command again. */
  private static isRefused(e: unknown): boolean {
    return framer.retry.isDefinitive(e) || UnauthorizedError.matches(e);
  }

  private async closeWriter(writer: framer.Writer): Promise<void> {
    try {
      await writer.close();
    } catch (e) {
      if (!Controller.isWriterEnded(e)) throw errors.fromUnknown(e);
    } finally {
      // Another command can have opened the next writer during the close.
      if (this.writer === writer) this.writer = undefined;
    }
  }

  /** @throws {ValidationError} if a release came since the tenure, or closes now. */
  private checkTenure(tenure: symbol | null): void {
    if (tenure != null && tenure === this.tenure) return;
    throw new ValidationError(RELEASED);
  }

  private async ensureWriter(
    tenure: symbol | null,
    message?: string,
    quiet?: boolean,
  ): Promise<void> {
    this.checkTenure(tenure);
    if (this.writer != null) return;
    await this.doAcquire(message, quiet);
    // A disabled controller drops the request without an error.
    if (!this.state.disabled) this.checkTenure(tenure);
  }

  /** @returns true when the writer had ended, and fn succeeded on a new one. */
  private async withRetry(
    fn: () => Promise<void>,
    {
      message,
      tenure = this.tenure,
      quiet,
    }: { message?: string; tenure?: symbol | null; quiet?: boolean } = {},
  ): Promise<boolean> {
    if (this.state.disabled) return false;
    await this.ensureWriter(tenure, message, quiet);
    const { writer } = this;
    try {
      await fn();
      return false;
    } catch (e) {
      // The end of the writer showed this error, so a second status would repeat it.
      if (e === this.lostErr) return false;
      if (!Controller.isWriterEnded(e)) throw errors.fromUnknown(e);
      // Another command can have opened the next writer already.
      if (writer != null && this.writer === writer) await this.closeWriter(writer);
      await this.ensureWriter(tenure, message, quiet);
      await fn();
      return true;
    }
  }

  /**
   * Asks the Core whether it took the writes of the writer. Control can move between
   * writers, and only a commit reports a dropped write.
   * @throws UnauthorizedError when the Core dropped a write.
   */
  private async confirm(writer: framer.Writer | undefined): Promise<void> {
    const res = await writer?.commitResult();
    if (res?.authorized === false)
      throw new UnauthorizedError(
        "Control was lost before the command was sent. Take control, then send the command again.",
      );
  }

  /**
   * Writes to the channels of the controller, as {@link framer.Writer.write} does.
   * @throws ValidationError when control is released before the write is sent.
   * @throws UnauthorizedError when another writer takes control before it is resent.
   */
  async set(
    channelsOrData:
      | channel.Params
      | framer.CrudeFrame
      | Record<channel.Key | channel.Name, framer.CrudeSamples>,
    series?: framer.CrudeSamples | framer.CrudeSamples[],
  ): Promise<void> {
    const resent = await this.withRetry(
      async () => await this.writer?.write(channelsOrData, series),
    );
    if (resent) await this.confirm(this.writer);
  }

  /**
   * Sets the authority of the controller on some channels.
   * @param message - What the status says when no writer opens for it.
   * @throws ValidationError when control is released before the change is sent.
   */
  async setAuthority(
    channels: channel.Key[],
    value: control.Authority,
    message?: string,
  ): Promise<void> {
    await this.withRetry(
      async () =>
        await this.writer?.setAuthority(new Map(channels.map((k) => [k, value]))),
      { message },
    );
  }

  deleteTelem(t: AetherControllerTelem): void {
    this.registry.delete(t);
    this.updateNeedsControlOf();
  }

  /** @implements telem.Factory to create telemetry that is bound to this controller. */
  create<T>(spec: telem.Spec): T | null {
    if (spec.type !== SetChannelValue.TYPE) return null;
    const sink = new SetChannelValue(this, this.internal.runAsync, spec.props);
    this.registry.add(sink);
    this.updateNeedsControlOf();
    return sink as T;
  }
}

// existingKeys returns the keys of channels, each once. It throws NotFoundError for a
// channel that does not exist.
const existingKeys = async (
  client: Synnax,
  channels: channel.Key[],
): Promise<channel.Key[]> => {
  const chans = await client.channels.retrieve(channels);
  const found = new Set(chans.map(({ key }) => key));
  const missing = channels.find((key) => !found.has(key));
  if (missing != null) throw new NotFoundError(`Found no channel with key ${missing}`);
  return Array.from(found);
};

type CommandValue = number | string;

export const setChannelValuePropsZ = z.object({
  channel: z.number(),
  /** The unit of the values. Empty, or text that names no unit, never converts. */
  units: z.string().default(""),
});

export type SetChannelValueProps = z.input<typeof setChannelValuePropsZ>;

export class SetChannelValue
  extends telem.AbstractSink<typeof setChannelValuePropsZ>
  implements telem.Sink<CommandValue>, AetherControllerTelem
{
  static readonly TYPE = "controlled-numeric-telem-sink";

  private readonly controller: Controller;
  private readonly runAsync: status.ErrorHandler;
  schema = setChannelValuePropsZ;

  constructor(controller: Controller, runAsync: status.ErrorHandler, props: unknown) {
    super(props);
    this.controller = controller;
    this.runAsync = runAsync;
  }

  get channel(): channel.Key {
    return this.props.channel;
  }

  /** Takes a new unit in place, so the controller keeps its writer. */
  update(props: unknown): boolean {
    const next = this.parseProps(props);
    if (next.channel !== this.props.channel) return false;
    this.setProps(next);
    return true;
  }

  override cleanup(): void {
    this.controller.deleteTelem(this);
  }

  set(...values: CommandValue[]): void {
    this.command(values);
  }

  endHold(value: CommandValue): void {
    this.command([value], true);
  }

  private command(values: CommandValue[], anyAge: boolean = false): void {
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) throw new DisconnectedError("No Core connected");
      if (this.channel === 0)
        throw new ValidationError("No command channel specified for actuator");
      await this.controller.command(this.channel, values, {
        units: this.props.units,
        anyAge,
      });
    }, "Failed to command channel");
  }
}

/** @returns the spec of a sink that commands a channel with numbers. */
export const setChannelValue = (props: SetChannelValueProps): telem.NumberSinkSpec => ({
  type: SetChannelValue.TYPE,
  props,
  variant: "sink",
  valueType: "number",
});

/** @returns the spec of a sink that commands a channel with text. */
export const setChannelStringValue = (
  props: SetChannelValueProps,
): telem.StringSinkSpec => ({
  type: SetChannelValue.TYPE,
  props,
  variant: "sink",
  valueType: "string",
});

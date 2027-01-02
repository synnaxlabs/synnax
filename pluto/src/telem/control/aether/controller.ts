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
  control as xcontrol,
  deep,
  type destructor,
  errors,
  id,
  observe,
  sync,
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

export const controllerStateZ = z.object({
  name: z.string(),
  authority: z.number().default(0),
  // What the controller commands for, such as a schematic.
  source: xcontrol.referenceZ.optional(),
  status: statusZ.optional(),
  needsControlOf: channel.keyZ.array().default([]),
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
const COMMAND_FAILED = "Failed to command channel";

/** Says that a command was not sent. The cause says why, and a status shows both. */
class UnsentError extends Error {}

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

/** What a change of authority did. */
interface AuthorityChange {
  /** Whether the Core took the change for every channel. */
  complete: boolean;
  /**
   * The channels of each writer that did not take the change, and why. It leaves out
   * those whose writer did not open, as a status already says so.
   */
  failures: [channel.Key[], Error][];
}

/** A request that a writer took. */
interface Sent {
  writer: framer.Writer;
  /** Whether the writer before it had ended, so this one got the request again. */
  isResent: boolean;
}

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
  /**
   * The open writer of each channel. The Core adds no channel to an open writer, so a
   * channel that comes while the controller has control gets a writer of its own.
   */
  private readonly writers = new Map<channel.Key, framer.Writer>();
  /** The authority that the writer of each channel has on the Core. */
  private readonly authorities = new Map<channel.Key, control.Authority>();
  /** The channels whose writer ended with no release. The next open takes them back. */
  private readonly lost = new Set<channel.Key>();
  /**
   * The keys of the control subjects of the writers since the controller last had none.
   * They outlive the writers, whose release can reach the control state later.
   */
  private readonly subjectKeys = new Set<string>();
  /**
   * The unit of each channel that the writer opened in. A corrected label changes the
   * text of a unit, and never its key.
   */
  private readonly unitKeys = new Map<channel.Key, channel.UnitKey>();
  /** Why writers ended with no release. The status of each is already shown. */
  private readonly lostErrs = new WeakSet<Error>();
  /**
   * Changes with each release, and is null while a release closes the writer. A
   * command opens a writer only while it is the same, so it never undoes a release.
   */
  private tenure: symbol | null = Symbol("tenure");
  private acquirePromise?: Promise<void>;
  /**
   * What the status says when the writer that opens now fails to. Undefined while only
   * commands wait for it, as each command shows its own status.
   */
  private openMessage?: string;
  /** Why the newest open gave no writer, or left out a channel it was asked for. */
  private openErr?: Error;
  /** Set while an acquisition the user asked for is in flight. The disabled bar does
   * not apply to it: taking control is what clears the bar. */
  private acquireExplicit = false;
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
  /**
   * The newest change of authority in progress on each channel. The Core can still
   * refuse it, so until it ends the wanted authority is not certain.
   */
  private readonly changes = new Map<channel.Key, Promise<unknown>>();
  /** The commands not sent yet. A release waits for them, as it closes the writer. */
  private readonly commands = new Set<Promise<void>>();
  /** Notifies when {@link holds} or {@link authorityOf} can give another answer. */
  private readonly holdsObs = new observe.Observer<void>();
  /** Failed channel lookups share one status, so a burst of failures shows once. */
  private readonly lookupStatusKey = id.create();

  constructor(
    props: aether.ComponentConstructorProps,
    openWriter: OpenWriter = defaultOpenWriter,
  ) {
    super(props);
    this.openWriter = openWriter;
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
    if (this.state.disabled && this.state.status === "acquired") this.release();
  }

  /** The cluster this controller is bound to, or null while disconnected. */
  get client(): Synnax | null {
    return this.internal.client;
  }

  override afterDelete(): void {
    this.release();
  }

  /**
   * @returns true when the subject is a writer of this controller. The control state
   * can name a new writer before the reply to its open brings its key, so while one
   * opens, any subject with the source of this controller counts.
   */
  holds({ key, source }: control.Subject): boolean {
    if (this.subjectKeys.has(key)) return true;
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
   * @returns The error for each channel that no longer exists.
   */
  private async doUpdateNeedsControlOf(): Promise<Map<channel.Key, Error>> {
    const missing = new Map<channel.Key, Error>();
    const { client } = this.internal;
    if (client == null) return missing;

    const asked = this.commanded();
    const chans = await client.channels.retrieve(Array.from(asked));
    const found = new Set(chans.map(({ key }) => key));
    for (const key of asked) {
      if (found.has(key)) continue;
      try {
        await client.channels.retrieve(key);
        found.add(key);
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
        missing.set(key, errors.fromUnknown(e));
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
    this.internal.runAsync(() => this.request(() => this.doRelease()), {
      message: RELEASE_FAILED,
      name: this.state.name,
    });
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

  /** Returns control of some channels, and closes every writer with the last one. */
  returnChannels(channels: channel.Key[]): void {
    this.internal.runAsync(() => this.request(() => this.doReturnChannels(channels)), {
      message: RETURN_FAILED,
      name: this.state.name,
    });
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
    const widens = this.hasWriter || this.acquirePromise != null;
    // The end of an earlier request can have cleared it.
    this.acquireExplicit = !this.hasWriter;
    if (!this.hasWriter) {
      this.wantAll();
      await this.doAcquire(ACQUIRE_FAILED);
    }
    if (!widens || !this.hasWriter) return;
    const { needsControlOf, authority } = this.state;
    const change = await this.changeAuthority(
      needsControlOf,
      authority,
      ACQUIRE_FAILED,
    );
    if (change.complete) this.wantAll();
    await this.reportFailed(change, needsControlOf, ACQUIRE_FAILED);
  }

  private async doTakeChannels({
    channels,
    absolute,
  }: z.infer<typeof takeZ>): Promise<void> {
    const { client } = this.internal;
    if (client == null) throw new DisconnectedError("No Core connected");
    if (this.state.disabled) return;
    if (this.acquirePromise != null) await this.acquirePromise;
    const keys = await existingKeys(client, channels);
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
    const opens = !this.hasWriter;
    if (opens) {
      this.wanted.clear();
      this.partial = true;
    }
    const change = await this.changeAuthority(keys, authority, TAKE_FAILED);
    // A release during the open wants every channel again.
    if (opens && !this.hasWriter && this.partial) {
      before.forEach((value, key) => this.wanted.set(key, value));
      this.partial = wasPartial;
    }
    await this.reportFailed(change, keys, TAKE_FAILED);
  }

  /**
   * Shows why channels did not take a change, and names them when they are only some of
   * those asked for.
   */
  private async reportFailed(
    { failures }: AuthorityChange,
    asked: channel.Key[],
    message: string,
  ): Promise<void> {
    for (const [keys, err] of failures) {
      const isPart = keys.length < asked.length;
      const text = isPart ? await this.failedText(keys) : undefined;
      this.addPartStatus(text, err, message);
    }
  }

  /** Says what a request that failed left behind on channels that share a writer. */
  private async failedText(keys: channel.Key[]): Promise<string> {
    const names = await this.namesOf(keys);
    return keys.some((key) => this.writers.has(key))
      ? `Control of ${names} did not change.`
      : `This view has no control of ${names}.`;
  }

  private async unsent(keys: channel.Key[], cause?: Error): Promise<UnsentError> {
    return new UnsentError(`The command to ${await this.namesOf(keys)} was not sent`, {
      cause,
    });
  }

  private async namesOf(keys: channel.Key[]): Promise<string> {
    const names = new Map<channel.Key, string>();
    try {
      const chans = (await this.internal.client?.channels.retrieve(keys)) ?? [];
      chans.forEach(({ key, name }) => names.set(key, name));
    } catch {
      // The connection can be lost here. The key still names the channel.
    }
    return keys.map((key) => names.get(key) ?? key.toString()).join(", ");
  }

  private async doReturnChannels(channels: channel.Key[]): Promise<void> {
    if (this.acquirePromise != null) await this.acquirePromise;
    // With no writer, this controller holds no control.
    if (!this.hasWriter) return;
    const holdsNone = this.state.needsControlOf.every(
      (key) =>
        !this.writers.has(key) ||
        channels.includes(key) ||
        this.authorityOf(key) === control.ZERO_AUTHORITY,
    );
    if (holdsNone) {
      // The release clears them. Until then, a reader must not see a loss.
      channels.forEach((key) => this.wanted.set(key, control.ZERO_AUTHORITY));
      return await this.doRelease(RETURN_FAILED);
    }
    const change = await this.changeAuthority(
      channels,
      control.ZERO_AUTHORITY,
      RETURN_FAILED,
    );
    await this.reportFailed(change, channels, RETURN_FAILED);
  }

  /**
   * Writes values to a channel, and takes the channel back first if it is free.
   * @param units - The unit of the values. Empty, or text that names no unit, writes
   * them as they are.
   * @throws ValidationError when the values do not convert to the unit of the writer,
   * when another writer keeps a channel that this controller has not taken yet, or when
   * control is released before they are sent.
   * @throws UnauthorizedError when another writer takes control before they are resent.
   */
  async command(
    key: channel.Key,
    values: CommandValue[],
    units: string = "",
  ): Promise<void> {
    const { tenure } = this;
    const command = this.claim(key, tenure).then(async () => {
      await this.send(
        [key],
        async (writer) =>
          await writer.write(key, await this.convert(key, values, units)),
        undefined,
        tenure,
      );
    });
    this.commands.add(command);
    try {
      await command;
    } finally {
      this.commands.delete(command);
    }
  }

  /**
   * Takes back a channel this controller gave up, before a command to it, unless
   * another writer holds it now.
   * @throws {ValidationError} if the channel has no writer here and another keeps it.
   */
  private async claim(key: channel.Key, tenure: symbol | null): Promise<void> {
    const { client } = this.internal;
    if (client == null || !this.hasWriter) return;
    let change = this.changes.get(key);
    while (change != null) {
      await Promise.allSettled([change]);
      change = this.changes.get(key);
    }
    if (this.writers.has(key) && this.authorityOf(key) >= this.state.authority) return;
    await this.track([key], this.takeBack(client, key, tenure));
  }

  /** Keeps a change of authority in {@link changes} until it ends. */
  private track<T>(channels: channel.Key[], change: Promise<T>): Promise<T> {
    channels.forEach((key) => this.changes.set(key, change));
    const clear = (): void =>
      channels.forEach((key) => {
        if (this.changes.get(key) === change) this.changes.delete(key);
      });
    void change.then(clear, clear);
    return change;
  }

  private async takeBack(
    client: Synnax,
    key: channel.Key,
    tenure: symbol | null,
  ): Promise<void> {
    if (!this.writers.has(key)) {
      await this.checkTakeable(client, key);
      if (this.authorityOf(key) >= this.state.authority) return;
    }
    if ((await this.othersOn(client, [key])).length > 0) return;
    this.checkTenure(tenure);
    const { failures } = await this.applyAuthority([key], this.state.authority);
    for (const [keys, err] of failures)
      throw err instanceof UnsentError ? err : await this.unsent(keys, err);
  }

  /**
   * The Core drops a write to a channel that another writer keeps, with no error.
   * @throws {ValidationError} if a new writer would not get control of the channel.
   */
  private async checkTakeable(client: Synnax, key: channel.Key): Promise<void> {
    const others = await this.othersOn(client, [key]);
    if (others.length === 0) return;
    const { name, virtual, concurrency } = await client.channels.retrieve(key);
    const isShared = virtual && concurrency === xcontrol.Concurrency.shared;
    const own = this.authorityOf(key);
    // On equal authority the first writer keeps a channel that is not shared.
    const keeper = others.find(({ authority }) =>
      isShared ? authority > own : authority >= own,
    );
    if (keeper == null) return;
    throw new ValidationError(
      `${keeper.subject.name} has control of ${name}, so the command was not sent. Take control of ${name}, then send the command again.`,
    );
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

  private get hasWriter(): boolean {
    return this.writers.size > 0;
  }

  /** @returns whether each channel has an open writer, and at least one is open. */
  private covers(keys: channel.Key[]): boolean {
    return this.hasWriter && keys.every((key) => this.writers.has(key));
  }

  /** Forgets a writer, and returns the channels that it had. */
  private drop(writer: framer.Writer): channel.Key[] {
    const keys = Array.from(this.writers.keys()).filter(
      (key) => this.writers.get(key) === writer,
    );
    keys.forEach((key) => this.writers.delete(key));
    return keys;
  }

  /**
   * @returns the channels that the next writer opens on. The first writer takes every
   * channel. A later one takes only what was asked for or lost, so a symbol that
   * another person adds takes no control before a person here commands it.
   */
  private channelsToOpen(asked: channel.Key[]): channel.Key[] {
    const { needsControlOf } = this.state;
    const keys = new Set([
      ...needsControlOf.filter((key) => !this.hasWriter || this.lost.has(key)),
      ...asked,
    ]);
    return Array.from(keys).filter((key) => !this.writers.has(key));
  }

  /**
   * Opens a writer on the channels that {@link channelsToOpen} gives, or waits for the
   * one that opens now. It throws nothing. A failure shows a status with the message,
   * or none without one, and {@link openErr} says why.
   */
  private async doAcquire(
    message: string | undefined,
    asked: channel.Key[] = [],
  ): Promise<void> {
    // With a writer open, a request that waits here tries again on its own.
    if (this.acquirePromise == null || !this.hasWriter) this.openMessage ??= message;
    if (this.acquirePromise != null) return await this.acquirePromise;
    this.acquirePromise = this.doAcquireImpl(asked);
    try {
      await this.acquirePromise;
    } finally {
      this.acquirePromise = undefined;
      this.openMessage = undefined;
      this.acquireExplicit = false;
      this.holdsObs.notify();
    }
  }

  private async doAcquireImpl(asked: channel.Key[]): Promise<void> {
    const { client, addStatus } = this.internal;
    const { name } = this.state;
    const warn = (description: string): void => {
      this.openErr = new ValidationError(description);
      const message = this.openMessage;
      if (message != null)
        addStatus({ variant: "warning", name, message, description });
    };
    if (client == null) return warn("No Core is connected.");

    try {
      const missing = await this.doUpdateNeedsControlOf();
      if (missing.size > 0 && !this.hasWriter)
        addStatus({
          variant: "warning",
          name,
          message: "Skipped deleted channels",
          description: [
            "Some symbols use channels that no longer exist.",
            ...Array.from(missing.values(), (e) => e.message),
          ].join("\n"),
        });
      asked.forEach((key) => (this.openErr = missing.get(key) ?? this.openErr));
      const keys = this.channelsToOpen(asked.filter((key) => !missing.has(key)));
      if (keys.length === 0 && this.hasWriter) return;
      if (keys.length === 0) return warn("No symbols control any channels.");

      // Each command arrives alone, so each channel has times of its own. The Core
      // refuses a kind of time on a writer with no stored data channel.
      const channels = await client.channels.retrieve(keys);
      const timeGroups = channels.filter((c) => !c.virtual).map((c) => [c.key]);
      // A writer that names its unit keeps it when the unit of the channel changes.
      const units = Object.fromEntries(
        channels
          .filter((c) => c.unit !== "" && unit.measures(c.dataType))
          .map((c) => [c.key, c.unit]),
      );
      const authorities = keys.map((key) => this.authorityOf(key));
      const writer = await this.openWriter(client, {
        channels: keys,
        controlSubject: { name: this.state.name, source: this.state.source },
        authorities,
        units,
        ...(timeGroups.length > 0 && { timeGroups, arrivalTimed: true }),
      });
      if (!this.hasWriter) this.subjectKeys.clear();
      this.subjectKeys.add(writer.subjectKey);
      keys.forEach((key, i) => {
        this.writers.set(key, writer);
        this.authorities.set(key, authorities[i]);
        this.lost.delete(key);
      });
      channels.forEach((c) => this.unitKeys.set(c.key, c.unitKey));
      // disabled can turn on while the writer opens. afterUpdate cannot catch that,
      // because the status is not acquired yet.
      if (!this.acquireExplicit && this.state.disabled)
        return await this.closeAndRelease();
      this.setState((p) => ({ ...p, status: "acquired" }));
      writer.onEnd((err) => this.handleEnd(writer, err));
    } catch (err) {
      this.openErr = errors.fromUnknown(err);
      const { hasWriter, openMessage: message } = this;
      if (!hasWriter) this.setState((p) => ({ ...p, status: "failed" }));
      if (message == null) return;
      if (!hasWriter) return addStatus(cstatus.fromException(err, { message, name }));
      const failed = asked.filter((key) => !this.writers.has(key));
      this.addPartStatus(await this.failedText(failed), err, message);
    }
  }

  /** Drops a writer that ended with no release. The next command opens a new one. */
  private handleEnd(writer: framer.Writer, err: Error): void {
    const keys = this.drop(writer);
    if (keys.length === 0) return;
    keys.forEach((key) => this.lost.add(key));
    if (!this.hasWriter) this.setState((p) => ({ ...p, status: "failed" }));
    // The Console already shows a lost connection and an ended session.
    if (Controller.isWriterEnded(err) || SessionEndedError.matches(err)) return;
    this.lostErrs.add(err);
    if (this.hasWriter) return void this.reportLost(keys, err);
    this.internal.addStatus(
      cstatus.fromException(err, { message: "Lost control", name: this.state.name }),
    );
  }

  private async reportLost(keys: channel.Key[], err: Error): Promise<void> {
    const text = `This view no longer has control of ${await this.namesOf(keys)}.`;
    this.addPartStatus(text, err, "Lost control of some channels");
  }

  /** Shows an error. The text names its channels when it touches only some of them. */
  private addPartStatus(text: string | undefined, err: unknown, message: string): void {
    const { name } = this.state;
    this.internal.addStatus(
      cstatus.fromException(err, { message, name, description: text }),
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
    const byWriter = Map.groupBy(
      this.writers.keys(),
      (key) => this.writers.get(key) as framer.Writer,
    );
    const failures: [channel.Key[], unknown][] = [];
    await Promise.all(
      Array.from(byWriter, async ([writer, keys]) => {
        try {
          await writer.close();
        } catch (err) {
          // The Core frees a writer's control when its session or its connection ends.
          if (!SessionEndedError.matches(err) && !Controller.isConnectionLost(err))
            failures.push([keys, err]);
        }
      }),
    );
    this.wantAll();
    this.setState((p) => ({ ...p, status: "released" }));
    this.writers.clear();
    this.lost.clear();
    this.tenure = Symbol("tenure");
    for (const [keys, err] of failures) {
      const text =
        byWriter.size > 1
          ? `The writer of ${await this.namesOf(keys)} did not close.`
          : undefined;
      this.addPartStatus(text, err, message);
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

  private async closeWriter(writer: framer.Writer): Promise<void> {
    try {
      await writer.close();
    } catch (e) {
      if (!Controller.isWriterEnded(e)) throw errors.fromUnknown(e);
    } finally {
      // A handler of the end can have dropped it, and a command opened the next one.
      this.drop(writer).forEach((key) => this.lost.add(key));
    }
  }

  /** @throws {ValidationError} if a release came since the tenure, or closes now. */
  private checkTenure(tenure: symbol | null): void {
    if (tenure != null && tenure === this.tenure) return;
    throw new ValidationError(
      "Control was released before the command was sent. To take control again, send the command again.",
    );
  }

  /**
   * Opens a writer of the channels when there is none.
   * @param message - What the status says when none opens.
   * @throws {UnsentError} if none opens and there is no message.
   */
  private async ensureWriter(
    keys: channel.Key[],
    tenure: symbol | null,
    message?: string,
  ): Promise<void> {
    this.checkTenure(tenure);
    while (!this.covers(keys)) {
      const joined = this.acquirePromise != null;
      await this.doAcquire(message, keys);
      // A disabled controller drops the request without an error.
      if (!this.state.disabled) this.checkTenure(tenure);
      // A writer that opened for another request can leave out some of the channels.
      if (!joined || !this.hasWriter) break;
    }
    if (message == null && !this.state.disabled && !this.covers(keys))
      throw await this.unsent(keys, this.openErr);
  }

  /** The writer of the channels, or any writer when the caller names none. */
  private writerOf([key]: channel.Key[]): framer.Writer | undefined {
    return key == null ? this.writers.values().next().value : this.writers.get(key);
  }

  /**
   * Calls fn with the writer of the channels, which it opens first when there is none.
   * It calls nothing when no writer opens and the open showed why.
   * @param keys - Channels that share one writer. Empty lets fn use any writer.
   * @param message - What the status says when no writer opens.
   * @returns the writer that fn succeeded on, or null when there was none.
   * @throws {UnsentError} if no writer opens and there is no message.
   */
  private async withRetry(
    keys: channel.Key[],
    fn: (writer: framer.Writer) => Promise<void>,
    message?: string,
    tenure: symbol | null = this.tenure,
  ): Promise<Sent | null> {
    if (this.state.disabled) return null;
    await this.ensureWriter(keys, tenure, message);
    const writer = this.writerOf(keys);
    if (writer == null) return null;
    try {
      await fn(writer);
      return { writer, isResent: false };
    } catch (e) {
      // The end of the writer showed this error, so a second status would repeat it.
      if (e instanceof Error && this.lostErrs.has(e)) return null;
      if (!Controller.isWriterEnded(e)) throw errors.fromUnknown(e);
      // Another command can have opened the next writer already.
      if (this.writerOf(keys) === writer) await this.closeWriter(writer);
      await this.ensureWriter(keys, tenure, message);
      const next = this.writerOf(keys);
      if (next == null) return null;
      await fn(next);
      return { writer: next, isResent: true };
    }
  }

  /** Sends a write, and fails when the Core drops one that a new writer sent again. */
  private async send(
    keys: channel.Key[],
    fn: (writer: framer.Writer) => Promise<void>,
    message?: string,
    tenure?: symbol | null,
  ): Promise<void> {
    const sent = await this.withRetry(keys, fn, message, tenure);
    if (sent == null || !sent.isResent) return;
    // Control can move between writers, and only a commit reports a dropped write.
    const { authorized } = await sent.writer.commitResult();
    if (!authorized)
      throw new UnauthorizedError(
        "Control was lost before the command was sent. Take control, then send the command again.",
      );
  }

  /**
   * Writes to channels that share one writer, as {@link framer.Writer.write} does.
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
    const keys = typeof channelsOrData === "number" ? [channelsOrData] : [];
    await this.send(
      keys,
      async (writer) => await writer.write(channelsOrData, series),
      ACQUIRE_FAILED,
    );
  }

  /**
   * Sets the authority of the controller on some channels.
   * @param message - What the status says when no writer opens for it.
   * @throws ValidationError when control is released before the change is sent.
   */
  async setAuthority(
    channels: channel.Key[],
    value: control.Authority,
    message: string = ACQUIRE_FAILED,
  ): Promise<void> {
    const { failures } = await this.changeAuthority(channels, value, message);
    for (const [, err] of failures) throw err;
  }

  /**
   * Sets the authority of some channels, each on its own writer, and opens a writer for
   * those that have none. One writer can take the change while the Core refuses it on
   * another. When it ends, the wanted authority of each channel is the one that the
   * Core took, however it ends, so a caller never sets it.
   * @throws {ValidationError} if control is released before the change is sent.
   * @throws {UnsentError} if no writer opens and there is no message.
   */
  private async changeAuthority(
    channels: channel.Key[],
    value: control.Authority,
    message?: string,
  ): Promise<AuthorityChange> {
    return await this.track(channels, this.applyAuthority(channels, value, message));
  }

  /** {@link changeAuthority} for a caller that tracks the change itself. */
  private async applyAuthority(
    channels: channel.Key[],
    value: control.Authority,
    message?: string,
  ): Promise<AuthorityChange> {
    const change: AuthorityChange = { complete: true, failures: [] };
    if (this.state.disabled) return change;
    const before = new Map(channels.map((key) => [key, this.wanted.get(key)]));
    channels.forEach((key) => this.wanted.set(key, value));
    try {
      await this.sendAuthority(change, channels, value, message);
    } finally {
      before.forEach((previous, key) => {
        const isOpen = this.writers.has(key);
        const accepted = isOpen ? this.authorities.get(key) : undefined;
        // A release, or a later change, already set what it wants. Another change to
        // the same value can have failed, and put the old authority back.
        if (this.wanted.get(key) !== value && accepted !== value) return;
        let authority = previous;
        if (isOpen) authority = accepted;
        else if (value === control.ZERO_AUTHORITY) authority = value;
        if (authority == null) this.wanted.delete(key);
        else this.wanted.set(key, authority);
      });
    }
    return change;
  }

  private async sendAuthority(
    change: AuthorityChange,
    channels: channel.Key[],
    value: control.Authority,
    message?: string,
  ): Promise<void> {
    const { tenure } = this;
    const held = channels.filter((key) => this.writers.has(key));
    // A channel with no writer has no control to return.
    const asked = value === control.ZERO_AUTHORITY ? held : channels;
    if (asked.length === 0) return;
    await this.ensureWriter(asked, tenure, message);
    const byWriter = Map.groupBy(asked, (key) => this.writers.get(key));
    await Promise.all(
      Array.from(byWriter, async ([writer, keys]) => {
        // The open showed why these channels have no writer.
        if (writer == null) {
          change.complete = false;
          return;
        }
        // A writer that opened for this change opened with the value.
        const isSet = (key: channel.Key): boolean =>
          !held.includes(key) && this.authorities.get(key) === value;
        if (keys.every(isSet)) return;
        const authorities = new Map(keys.map((key) => [key, value]));
        try {
          const sent = await this.withRetry(
            keys,
            async (writer) => await writer.setAuthority(authorities),
            message,
            tenure,
          );
          if (sent != null) keys.forEach((key) => this.authorities.set(key, value));
          else change.complete = false;
        } catch (err) {
          change.complete = false;
          change.failures.push([keys, errors.fromUnknown(err)]);
        }
      }),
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
    const { name } = this.controller.state;
    this.runAsync(
      async () => {
        const { client } = this.controller.internal;
        if (client == null) throw new DisconnectedError("No Core connected");
        if (this.channel === 0)
          throw new ValidationError("No command channel specified for actuator");
        await this.controller.command(this.channel, values, this.props.units);
      },
      { message: COMMAND_FAILED, name },
    );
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

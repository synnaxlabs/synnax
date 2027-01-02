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
  private acquirePromise?: Promise<void>;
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

  /** Returns control of some channels, and closes the writer with the last one. */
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
    const widens = this.writer != null || this.acquirePromise != null;
    const before = new Map(this.wanted);
    const wasPartial = this.partial;
    this.wantAll();
    // The end of an earlier request can have cleared it.
    this.acquireExplicit = this.writer == null;
    if (this.writer == null) await this.doAcquire();
    if (!widens || this.writer == null) return;
    try {
      await this.setAuthority(this.state.needsControlOf, this.state.authority);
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
    const holdsNone = this.state.needsControlOf.every(
      (key) => this.authorityOf(key) === control.ZERO_AUTHORITY,
    );
    if (holdsNone) return await this.doRelease(RETURN_FAILED);
    try {
      await this.setAuthority(channels, control.ZERO_AUTHORITY, RETURN_FAILED);
    } catch (err) {
      // The Core still gives the channels to the writer.
      before.forEach(([key, authority]) => this.wanted.set(key, authority));
      throw errors.fromUnknown(err);
    }
  }

  /**
   * Writes values to a channel, and takes the channel back first if it is free.
   * @param units - The unit of the values. Empty, or text that names no unit, writes
   * them as they are.
   * @throws ValidationError when the values do not convert to the unit of the writer,
   * or when control is released before they are sent.
   * @throws UnauthorizedError when another writer takes control before they are resent.
   */
  async command(
    key: channel.Key,
    values: CommandValue[],
    units: string = "",
  ): Promise<void> {
    const { tenure } = this;
    const command = this.claim(key, tenure).then(
      async () =>
        await this.send(
          async () =>
            await this.writer?.write(key, await this.convert(key, values, units)),
          tenure,
        ),
    );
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
        `"${channel.displayName(ch)}" takes ${written}, and ${units} does not convert to it. ` +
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
  private async doAcquire(message: string = ACQUIRE_FAILED): Promise<void> {
    if (this.acquirePromise != null) return await this.acquirePromise;
    this.acquirePromise = this.doAcquireImpl(message);
    try {
      await this.acquirePromise;
    } finally {
      this.acquirePromise = undefined;
      this.acquireExplicit = false;
      this.holdsObs.notify();
    }
  }

  private async doAcquireImpl(message: string): Promise<void> {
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
      const needsControlOf = this.state.needsControlOf;
      if (needsControlOf.length === 0)
        return addStatus({
          variant: "warning",
          name,
          message,
          description: "No symbols control any channels.",
        });

      // Each command arrives alone, so each channel has times of its own. The Core
      // refuses a kind of time on a writer with no stored data channel.
      const channels = await client.channels.retrieve(needsControlOf);
      const timeGroups = channels.filter((c) => !c.virtual).map((c) => [c.key]);
      // A writer that names its unit keeps it when the unit of the channel changes.
      const units = Object.fromEntries(
        channels
          .filter((c) => c.unit !== "" && unit.measures(c.dataType))
          .map((c) => [c.key, c.unit]),
      );
      const writer = await this.openWriter(client, {
        channels: needsControlOf,
        controlSubject: { name: this.state.name, source: this.state.source },
        authorities: needsControlOf.map((key) => this.authorityOf(key)),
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
      this.setState((p) => ({ ...p, status: "failed" }));
      addStatus(cstatus.fromException(err, { message, name }));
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
    throw new ValidationError(
      "Control was released before the command was sent. To take control again, send the command again.",
    );
  }

  private async ensureWriter(tenure: symbol | null, message?: string): Promise<void> {
    this.checkTenure(tenure);
    if (this.writer != null) return;
    await this.doAcquire(message);
    // A disabled controller drops the request without an error.
    if (!this.state.disabled) this.checkTenure(tenure);
  }

  /** @returns true when the writer had ended, and fn succeeded on a new one. */
  private async withRetry(
    fn: () => Promise<void>,
    message?: string,
    tenure: symbol | null = this.tenure,
  ): Promise<boolean> {
    if (this.state.disabled) return false;
    await this.ensureWriter(tenure, message);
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
      await this.ensureWriter(tenure, message);
      await fn();
      return true;
    }
  }

  /** Sends a write, and fails when the Core drops one that a new writer sent again. */
  private async send(fn: () => Promise<void>, tenure?: symbol | null): Promise<void> {
    if (!(await this.withRetry(fn, undefined, tenure))) return;
    // Control can move between writers, and only a commit reports a dropped write.
    const res = await this.writer?.commitResult();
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
      | Record<channel.Key | channel.Path, framer.CrudeSamples>,
    series?: framer.CrudeSamples | framer.CrudeSamples[],
  ): Promise<void> {
    await this.send(async () => await this.writer?.write(channelsOrData, series));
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
      message,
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
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) throw new DisconnectedError("No Core connected");
      if (this.channel === 0)
        throw new ValidationError("No command channel specified for actuator");
      await this.controller.command(this.channel, values, this.props.units);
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

// Copyright 2026 Synnax Labs, Inc.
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
  TimeStamp,
  ValidationError,
} from "@synnaxlabs/client";
import { EOF, StreamClosed, Unreachable } from "@synnaxlabs/freighter";
import type { theme } from "@synnaxlabs/lyra/theme";
import { array, color, type destructor, errors, id } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { flux } from "@/flux/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { telem } from "@/telem/aether";
import { Colors } from "@/telem/control/aether/colors";
import { listDefinition, type ListQuery } from "@/telem/control/aether/queries";

export const statusZ = z.enum(["acquired", "released", "overridden", "failed"]);
export type Status = z.infer<typeof statusZ>;

export const controllerStateZ = z.object({
  name: z.string(),
  authority: z.number().default(0),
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

interface InternalState {
  client: Synnax | null;
  instrumentation: Instrumentation;
  colors: Colors;
  addStatus: status.Adder;
  runAsync: status.ErrorHandler;
  theme: theme.Theme;
  telemCtx: telem.Context;
}

interface AetherControllerTelem extends telem.Telem {
  needsControlOf: (client: Synnax) => Promise<channel.Key[]>;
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

  private readonly registry = new Map<AetherControllerTelem, null>();
  private readonly openWriter: OpenWriter;
  private writer?: framer.Writer;
  /** Why the last writer ended with no release. Its status is already shown. */
  private lostErr?: Error;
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
  /** Failed channel lookups share one status, so a burst of failures shows once. */
  private readonly lookupStatusKey = id.create();

  constructor(
    props: aether.ComponentConstructorProps,
    openWriter: OpenWriter = defaultOpenWriter,
  ) {
    super(props);
    this.openWriter = openWriter;
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.instrumentation = alamos.useInstrumentation(ctx);
    i.addStatus = status.useAdder(ctx);
    i.runAsync = status.useErrorHandler(ctx);
    i.colors = Colors.use(ctx);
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
   * Collects the channels the registered telemetry writes. A channel deleted from the
   * Core is left out, so one stale symbol does not block control of the rest.
   * @returns The errors for the channels that no longer exist.
   */
  private async doUpdateNeedsControlOf(): Promise<Error[]> {
    const { client } = this.internal;
    if (client == null) return [];

    const keys = new Set<channel.Key>([]);
    const missing: Error[] = [];
    for (const telem of this.registry.keys())
      try {
        const telemKeys = await telem.needsControlOf(client);
        telemKeys.forEach((k) => k !== 0 && keys.add(k));
      } catch (e) {
        if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
        missing.push(errors.fromUnknown(e));
      }
    const nextKeys = Array.from(keys);
    if (!array.equalUnordered(this.state.needsControlOf, nextKeys))
      this.setState((p) => ({ ...p, needsControlOf: nextKeys }));
    return missing;
  }

  /** Takes every channel that no writer holds with more authority. */
  acquire(): void {
    this.acquireExplicit = true;
    this.wantAll();
    this.internal.runAsync(() => this.doAcquire(), {
      message: "Failed to acquire control",
      name: this.state.name,
    });
  }

  release(): void {
    this.internal.runAsync(() => this.doRelease(), {
      message: "Failed to release control",
      name: this.state.name,
    });
  }

  /**
   * Takes control of some channels, one step above their holder. It takes nothing when
   * the holder has absolute control.
   */
  takeChannels(take: Take): void {
    this.internal.runAsync(() => this.doTakeChannels(takeZ.parse(take)), {
      message: "Failed to take control",
      name: this.state.name,
    });
  }

  /** Returns control of some channels, and closes the writer with the last one. */
  returnChannels(channels: channel.Key[]): void {
    this.internal.runAsync(() => this.doReturnChannels(channels), {
      message: "Failed to return control",
      name: this.state.name,
    });
  }

  private wantAll(): void {
    this.wanted.clear();
    this.partial = false;
  }

  private get defaultAuthority(): control.Authority {
    return this.partial ? control.ZERO_AUTHORITY : this.state.authority;
  }

  private authorityOf(key: channel.Key): control.Authority {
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
        subject.key !== this.key && authority > control.ZERO_AUTHORITY,
    );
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
      : Math.max(this.state.authority, Math.min(held + 1, MAX_TAKE_AUTHORITY));
    // On equal authority the Core keeps the writer that opened first, which can be this
    // one, so the Core alone does not protect a holder with absolute control.
    if (authority <= held)
      throw new ValidationError(
        held === control.ABSOLUTE_AUTHORITY
          ? `${top.subject.name} has absolute control, which can't be taken.`
          : `${top.subject.name} has control that only absolute control can take.`,
      );
    const before = new Map(this.wanted);
    const wasPartial = this.partial;
    const opens = this.writer == null;
    if (opens) {
      this.wanted.clear();
      this.partial = true;
    }
    keys.forEach((key) => this.wanted.set(key, authority));
    try {
      if (opens) await this.doAcquire();
      else await this.setAuthority(keys, authority);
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
    channels.forEach((key) => this.wanted.set(key, control.ZERO_AUTHORITY));
    const holdsNone = this.state.needsControlOf.every(
      (key) => this.authorityOf(key) === control.ZERO_AUTHORITY,
    );
    if (holdsNone) return await this.doRelease();
    await this.setAuthority(channels, control.ZERO_AUTHORITY);
  }

  /**
   * Takes back a channel this controller gave up, before a command to it, unless
   * another writer holds it now.
   */
  async claim(key: channel.Key): Promise<void> {
    const { client } = this.internal;
    if (client == null || this.writer == null) return;
    if (this.authorityOf(key) >= this.state.authority) return;
    if ((await this.othersOn(client, [key])).length > 0) return;
    this.wanted.set(key, this.state.authority);
    await this.setAuthority([key], this.state.authority);
  }

  private updateNeedsControlOf(): void {
    void this.doUpdateNeedsControlOf().catch((err: unknown) => {
      // A closing schematic removes its symbols before the controller, so their lookups
      // fail after the operator has left it.
      if (this.deleted) return;
      this.internal.addStatus({
        ...cstatus.fromException(err, {
          message: "Failed to retrieve the channels to control",
          name: this.state.name,
        }),
        key: this.lookupStatusKey,
      });
    });
  }

  private async doAcquire(): Promise<void> {
    if (this.acquirePromise != null) return await this.acquirePromise;
    this.acquirePromise = this.doAcquireImpl();
    try {
      await this.acquirePromise;
    } finally {
      this.acquirePromise = undefined;
      this.acquireExplicit = false;
    }
  }

  private async doAcquireImpl(): Promise<void> {
    const { client, addStatus } = this.internal;
    const { name } = this.state;
    if (client == null)
      return addStatus({
        variant: "warning",
        name,
        message: "Failed to acquire control",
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
          message: "Failed to acquire control",
          description: "No symbols control any channels.",
        });

      // Each command arrives alone, so each channel has times of its own. The Core
      // refuses a kind of time on a writer with no stored data channel.
      const timeGroups = (await client.channels.retrieve(needsControlOf))
        .filter((c) => !c.virtual)
        .map((c) => [c.key]);
      const writer = await this.openWriter(client, {
        channels: needsControlOf,
        controlSubject: { key: this.key, name: this.state.name, person: true },
        authorities: needsControlOf.map((key) => this.authorityOf(key)),
        ...(timeGroups.length > 0 && { timeGroups, arrivalTimed: true }),
      });
      this.writer = writer;
      // disabled can turn on while the writer opens. afterUpdate cannot catch that,
      // because the status is not acquired yet.
      if (!this.acquireExplicit && this.state.disabled)
        return await this.closeAndRelease();
      this.setState((p) => ({ ...p, status: "acquired" }));
      writer.onEnd((err) => this.handleEnd(writer, err));
    } catch (err) {
      this.setState((p) => ({ ...p, status: "failed" }));
      addStatus(
        cstatus.fromException(err, { message: "Failed to acquire control", name }),
      );
    }
  }

  /** Drops a writer that ended with no release. The next command opens a new one. */
  private handleEnd(writer: framer.Writer, err: Error): void {
    if (this.writer !== writer) return;
    this.writer = undefined;
    this.setState((p) => ({ ...p, status: "failed" }));
    // The Console already shows a lost connection and an ended session.
    if (
      Controller.isRetryable(err) ||
      EOF.matches(err) ||
      framer.WriterClosedError.matches(err) ||
      SessionEndedError.matches(err)
    )
      return;
    this.lostErr = err;
    this.internal.addStatus(
      cstatus.fromException(err, { message: "Lost control", name: this.state.name }),
    );
  }

  private async doRelease(): Promise<void> {
    // A writer still opening would otherwise outlive the release.
    if (this.acquirePromise != null) await this.acquirePromise;
    await this.closeAndRelease();
  }

  private async closeAndRelease(): Promise<void> {
    try {
      await this.writer?.close();
    } catch (err) {
      // The Core frees a writer's control when its session ends.
      if (SessionEndedError.matches(err)) return;
      this.internal.addStatus(
        cstatus.fromException(err, {
          message: "Failed to release control",
          name: this.state.name,
        }),
      );
    } finally {
      this.wantAll();
      this.setState((p) => ({ ...p, status: "released" }));
      this.writer = undefined;
    }
  }

  private static isRetryable(e: unknown): boolean {
    return StreamClosed.matches(e) || Unreachable.matches(e);
  }

  private async closeWriter(): Promise<void> {
    try {
      await this.writer?.close();
    } catch (e) {
      if (!Controller.isRetryable(e)) throw errors.fromUnknown(e);
    } finally {
      this.writer = undefined;
    }
  }

  private async withRetry(fn: () => Promise<void>): Promise<void> {
    if (this.state.disabled) return;
    if (this.writer == null) await this.doAcquire();
    try {
      await fn();
    } catch (e) {
      // The end of the writer showed this error, so a second status would repeat it.
      if (e === this.lostErr) return;
      if (!Controller.isRetryable(e)) throw errors.fromUnknown(e);
      await this.closeWriter();
      await this.doAcquire();
      await fn();
    }
  }

  /** Writes to the channels of the controller, as {@link framer.Writer.write} does. */
  async set(
    channelsOrData:
      | channel.Params
      | framer.CrudeFrame
      | Record<channel.Key | channel.Name, framer.CrudeSamples>,
    series?: framer.CrudeSamples | framer.CrudeSamples[],
  ): Promise<void> {
    await this.withRetry(async () => await this.writer?.write(channelsOrData, series));
  }

  async setAuthority(channels: channel.Key[], value: control.Authority): Promise<void> {
    await this.withRetry(
      async () =>
        await this.writer?.setAuthority(new Map(channels.map((k) => [k, value]))),
    );
  }

  async releaseAuthority(keys: channel.Key[]): Promise<void> {
    // With no writer, this controller holds no control, so a release opens none.
    if (this.writer == null && this.acquirePromise == null) return;
    await this.withRetry(
      async () =>
        await this.writer?.setAuthority(
          new Map(keys.map((k) => [k, this.state.authority])),
        ),
    );
  }

  deleteTelem(t: AetherControllerTelem): void {
    this.registry.delete(t);
    this.updateNeedsControlOf();
  }

  /** @implements telem.Factory to create telemetry that is bound to this controller. */
  create<T>(spec: telem.Spec): T | null {
    const { internal: i } = this;
    const f = (): T | null => {
      switch (spec.type) {
        case SetChannelValue.TYPE: {
          const sink = new SetChannelValue(this, i.runAsync, spec.props);
          this.registry.set(sink, null);
          return sink as T;
        }
        case AuthoritySource.TYPE: {
          const source = new AuthoritySource(this, i.colors, i.runAsync, spec.props);
          this.registry.set(source, null);
          return source as T;
        }
        case AcquireChannelControl.TYPE: {
          const sink = new AcquireChannelControl(this, i.runAsync, spec.props);
          return sink as T;
        }
        default:
          return null;
      }
    };
    const t = f();
    if (t != null) this.updateNeedsControlOf();
    return t;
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

export const setChannelValuePropsZ = z.object({
  channel: z.number(),
});

export type SetChannelValueProps = z.infer<typeof setChannelValuePropsZ>;

export class SetChannelValue
  extends telem.AbstractSink<typeof setChannelValuePropsZ>
  implements telem.NumberSink, AetherControllerTelem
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

  invalidate(): void {}

  override cleanup(): void {
    this.controller.deleteTelem(this);
  }

  async needsControlOf(client: Synnax): Promise<channel.Key[]> {
    if (this.props.channel === 0) return [];
    return [(await client.channels.retrieve(this.props.channel)).key];
  }

  set(...values: number[]): void {
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) throw new DisconnectedError("No Core connected");
      if (this.props.channel === 0)
        throw new ValidationError("No command channel specified for actuator");
      await this.controller.claim(this.props.channel);
      await this.controller.set(this.props.channel, values);
    }, "Failed to command channel");
  }
}

export const setChannelValue = (props: SetChannelValueProps): telem.NumberSinkSpec => ({
  type: SetChannelValue.TYPE,
  props,
  variant: "sink",
  valueType: "number",
});

export const acquireChannelControlPropsZ = z.object({
  authority: z.number().default(control.ABSOLUTE_AUTHORITY),
  channels: z.number().array(),
});

export type AcquireChannelControlProps = z.infer<typeof acquireChannelControlPropsZ>;

export class AcquireChannelControl
  extends telem.AbstractSink<typeof acquireChannelControlPropsZ>
  implements telem.BooleanSink, AetherControllerTelem
{
  static readonly TYPE = "acquire-channel-control";
  private readonly controller: Controller;
  private readonly runAsync: status.ErrorHandler;
  schema = acquireChannelControlPropsZ;

  constructor(controller: Controller, runAsync: status.ErrorHandler, props: unknown) {
    super(props);
    this.controller = controller;
    this.runAsync = runAsync;
  }

  override cleanup(): void {
    this.controller.deleteTelem(this);
  }

  async needsControlOf(client: Synnax): Promise<channel.Key[]> {
    return await existingKeys(client, this.props.channels);
  }

  set(acquire: boolean): void {
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) return;
      const keys = await existingKeys(client, this.props.channels);
      if (!acquire) await this.controller.releaseAuthority(keys);
      else await this.controller.setAuthority(keys, this.props.authority);
    }, "Failed to set channel authority");
  }
}

export const acquireChannelControl = (
  props: AcquireChannelControlProps,
): telem.BooleanSinkSpec => ({
  type: AcquireChannelControl.TYPE,
  props,
  variant: "sink",
  valueType: "boolean",
});

export const authoritySourceProps = z.object({
  channels: z.number().array(),
});

export type AuthoritySourceProps = z.infer<typeof authoritySourceProps>;

export const authoritySourceDetailsZ = z.object({
  valid: z.boolean(),
  color: color.colorZ.optional(),
  authority: z.number(),
});

export type AuthoritySourceDetails = z.infer<typeof authoritySourceDetailsZ>;

export class AuthoritySource
  extends telem.AbstractSource<typeof authoritySourceProps>
  implements telem.StatusSource<typeof authoritySourceDetailsZ>, AetherControllerTelem
{
  static readonly TYPE = "controlled-status-source";
  private readonly colors: Colors;
  private readonly controller: Controller;
  private readonly retrieve: flux.Retrieve<ListQuery, control.KeyedState[]>;
  private readonly stopListening: destructor.Destructor;
  schema = authoritySourceProps;

  constructor(
    controller: Controller,
    colors: Colors,
    runAsync: status.ErrorHandler,
    props: unknown,
  ) {
    super(props);
    this.colors = colors;
    this.controller = controller;
    this.retrieve = new flux.Retrieve({
      definition: listDefinition,
      onChange: () => this.observer.notify(),
      onError: (error) => runAsync(error, "Failed to retrieve control state"),
    });
    this.stopListening = colors.onChange(() => this.observer.notify());
  }

  async needsControlOf(): Promise<channel.Key[]> {
    return [];
  }

  value(): telem.Result<cstatus.Status<typeof authoritySourceDetailsZ>> {
    const time = TimeStamp.now();
    const { channels } = this.props;
    if (channels.length === 0)
      return telem.success(
        cstatus.create<typeof authoritySourceDetailsZ>({
          name: this.controller.key,
          key: this.controller.key,
          variant: "disabled",
          message: "No channel",
          time,
          details: { valid: false, authority: 0 },
        }),
      );

    this.retrieve.update(this.controller.client, { keys: channels });
    const held = new Map(this.retrieve.value?.map((s) => [s.key, s]));
    const holders = channels.map((key) => held.get(key));
    const mine = (s?: control.KeyedState) => s?.subject.key === this.controller.key;
    // The controller shows as the holder only when it holds every channel.
    const state = holders.every(mine)
      ? holders[0]
      : holders.find((s) => s != null && !mine(s));

    if (state == null)
      return telem.success(
        cstatus.create<typeof authoritySourceDetailsZ>({
          name: this.controller.key,
          key: this.controller.key,
          variant: "disabled",
          message: "Uncontrolled",
          time,
          details: { valid: true, color: undefined, authority: 0 },
        }),
      );

    return telem.success(
      cstatus.create<typeof authoritySourceDetailsZ>({
        name: this.controller.key,
        key: state.subject.key,
        variant: state.subject.key === this.controller.key ? "success" : "error",
        message: `Controlled by ${state.subject.name}`,
        time,
        details: {
          valid: true,
          color: this.colors.get(state.subject.key),
          authority: state.authority,
        },
      }),
    );
  }

  override cleanup(): void {
    this.controller.deleteTelem(this);
    this.stopListening();
    this.retrieve.close();
  }
}

export const authoritySource = (
  props: AuthoritySourceProps,
): telem.StatusSourceSpec => ({
  type: AuthoritySource.TYPE,
  props,
  variant: "source",
  valueType: "status",
});

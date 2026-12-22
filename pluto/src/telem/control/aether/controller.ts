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
import { array, color, type destructor, errors, id, unique } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { flux } from "@/flux/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { telem } from "@/telem/aether";
import { Colors } from "@/telem/control/aether/colors";
import { describeLate } from "@/telem/control/aether/late";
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

export const controllerMethodsZ = {
  acquire: z.function({ input: z.tuple([]), output: z.void() }),
  release: z.function({ input: z.tuple([]), output: z.void() }),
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

  acquire(): void {
    this.acquireExplicit = true;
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
      const channels = await client.channels.retrieve(needsControlOf);
      const timeGroups = channels
        .filter((c) => !c.virtual && !c.isIndex)
        .map((c) => [c.key]);
      const writer = await this.openWriter(client, {
        channels: needsControlOf,
        controlSubject: { key: this.key, name: this.state.name },
        authorities: this.state.authority,
        ...(timeGroups.length > 0 && {
          timeGroups,
          arrivalTimed: true,
          // A command acts while a clock that is ahead times others on its channel.
          skipsLate: true,
        }),
      });
      this.writer = writer;
      // disabled can turn on while the writer opens. afterUpdate cannot catch that,
      // because the status is not acquired yet.
      if (!this.acquireExplicit && this.state.disabled)
        return await this.closeAndRelease();
      this.setState((p) => ({ ...p, status: "acquired" }));
      writer.onEnd((err) => this.handleEnd(writer, err));
      const names = new Map(channels.map((c) => [c.key, c.name]));
      writer.onLate((late) => this.handleLate(late, names));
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

  /** Warns of commands that the Core did not both store and send. */
  private handleLate(
    late: framer.LateSamples[],
    names: Map<channel.Key, channel.Name>,
  ): void {
    late.forEach(({ keys, outcome }) =>
      this.internal.addStatus({
        key: `${this.key}-late-${outcome}-${keys.join("-")}`,
        variant: "warning",
        name: this.state.name,
        ...describeLate(
          outcome,
          keys.map((k) => names.get(k) ?? k.toString()),
        ),
      }),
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

  /**
   * Gives the channels back to the authority of the controller. It never opens a
   * writer: with no writer, the controller holds no control.
   */
  async releaseAuthority(keys: channel.Key[]): Promise<void> {
    if (this.state.disabled) return;
    if (this.writer == null) {
      if (this.acquirePromise == null) return;
      // Waits as a take does, so a release never passes the take before it.
      await this.doAcquire();
    }
    try {
      await this.writer?.setAuthority(
        new Map(keys.map((k) => [k, this.state.authority])),
      );
    } catch (e) {
      // The end of the writer showed this error, so a second status would repeat it.
      if (e === this.lostErr) return;
      if (!Controller.isRetryable(e)) throw errors.fromUnknown(e);
      await this.closeWriter();
      this.setState((p) => ({ ...p, status: "failed" }));
    }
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

// controlKeys returns the keys that a write to channels needs control of: each channel
// and its index. It throws NotFoundError for a channel that does not exist.
const controlKeys = async (
  client: Synnax,
  channels: channel.Key[],
): Promise<channel.Key[]> => {
  const chans = await client.channels.retrieve(channels);
  const found = new Set(chans.map(({ key }) => key));
  const missing = channels.find((key) => !found.has(key));
  if (missing != null) throw new NotFoundError(`Found no channel with key ${missing}`);
  return unique.unique(
    chans.flatMap((c) => (c.index === 0 ? [c.key] : [c.key, c.index])),
  );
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
    const chan = await client.channels.retrieve(this.props.channel);
    const keys = [chan.key];
    if (chan.index !== 0) keys.push(chan.index);
    return keys;
  }

  set(...values: number[]): void {
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) throw new DisconnectedError("No Core connected");
      if (this.props.channel === 0)
        throw new ValidationError("No command channel specified for actuator");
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
    return await controlKeys(client, this.props.channels);
  }

  set(acquire: boolean): void {
    this.runAsync(async () => {
      const { client } = this.controller.internal;
      if (client == null) return;
      const keys = await controlKeys(client, this.props.channels);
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

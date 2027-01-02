// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, type Stream, type WebSocketClient } from "@synnaxlabs/freighter";
import {
  control,
  type destructor,
  disposable,
  errors,
  TimeSpan,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { SynnaxError } from "@/errors";
import {
  type ChannelRetriever,
  type CrudeSamples,
  inProject,
  unitParamsZ,
  WriteAdapter,
} from "@/framer/adapter";
import { WSWriterCodec } from "@/framer/codec";
import { type CrudeFrame, frameZ } from "@/framer/frame";
import { WriterCommand } from "@/framer/types.gen";
import { util } from "@/util";

/** Whether a writer persists its samples, streams them to subscribers, or both. */
export enum WriterMode {
  PersistStream = 1,
  Persist = 2,
  Stream = 3,
}

/** `autoIndexPersistInterval` that saves every auto commit to disk. */
export const ALWAYS_INDEX_PERSIST_ON_AUTO_COMMIT: TimeSpan = new TimeSpan(-1);

export class WriterClosedError
  extends /* @__PURE__ */ SynnaxError.sub("writer_closed")
{
  constructor() {
    super("WriterClosed");
  }
}

const writerModeZ = z.enum(WriterMode).or(
  z.enum(["persist", "stream", "persistStream"]).transform((mode) => {
    switch (mode) {
      case "persist":
        return WriterMode.Persist;
      case "stream":
        return WriterMode.Stream;
      case "persistStream":
        return WriterMode.PersistStream;
    }
  }),
);

/** A {@link WriterMode}, or its name as a string. */
export type CrudeWriterMode = z.input<typeof writerModeZ>;

const baseWriterConfigZ = z.object({
  /**
   * start sets where the time range that the writer claims begins. The claim keeps late
   * data of other callers out, and that of a writer that only persists also keeps their
   * deletes out. With no start, the writer claims no time until its first write, in
   * every mode. A writer opened with timeOf needs a start, and it must be a stored
   * stamp of that channel.
   */
  start: TimeStamp.z.optional(),
  /**
   * controlSubject says what opens the writer: a name, and the resource that it writes
   * for as source. Without a name, the Core names it "<owner> (<qualifier>)": the user
   * or rack that logged in, and its API key name or username. The Core makes the key of
   * the subject, which the writer holds as subjectKey.
   */
  controlSubject: control.writerSubjectZ.optional(),
  /** authorities set the control authority to set for each channel on the writer.
   * Defaults to absolute authority. If not working with concurrent control, it's best
   * to leave this as the default.
   */
  authorities: z
    .union([control.authorityZ.transform((a) => [a]), control.authorityZ.array()])
    .default([control.ABSOLUTE_AUTHORITY]),
  /** mode sets the persistence and streaming mode of the writer. The default mode is
   * WriterModePersistStream.
   */
  mode: writerModeZ.default(WriterMode.PersistStream),
  /**
   * errOnUnauthorized sets whether the writer fails to open when another writer
   * controls one of its channels. If false, the writer opens, and the Core drops its
   * writes to the channels that it does not control.
   */
  errOnUnauthorized: z.boolean().default(false),
  /**
   * enableAutoCommit determines whether the writer will automatically commit. If
   * enableAutoCommit is true, then the writer will commit after each write, and the
   * Core saves those commits to disk as autoIndexPersistInterval says.
   */
  enableAutoCommit: z.boolean().default(true),
  /**
   * autoIndexPersistInterval sets the least time between two saves of auto commits to
   * the disk of the Core. When the Core stops without warning, it can lose the samples
   * of the last interval. {@link ALWAYS_INDEX_PERSIST_ON_AUTO_COMMIT} saves every auto
   * commit. Zero gives the default of 1 second. The interval has no effect when
   * enableAutoCommit is false.
   */
  autoIndexPersistInterval: TimeSpan.z.default(TimeSpan.SECOND),
  /**
   * arrivalTimed causes the Core to stamp the samples when a write arrives, so a write
   * holds no time. The first sample of a write gets the time of its arrival, and each
   * later sample is 1 nanosecond after the one before it. The stamps of a writer always
   * increase.
   */
  arrivalTimed: z.boolean().default(false),
});

const netWriterConfigZ = baseWriterConfigZ.extend({
  keys: channel.keyZ.array().optional(),
  timeGroups: channel.keyZ.array().array().optional(),
  timeOf: channel.keyZ.optional(),
  units: z.record(channel.keyZ, z.string()).optional(),
});

export type NetWriterConfig = z.input<typeof netWriterConfigZ>;

// The writer config schema, with channels given as params.
const intermediateWriterConfigZ = baseWriterConfigZ.extend({
  ...channel.projectOptionsZ.shape,
  channels: channel.paramsZ,
  /**
   * timeGroups sets the channels that share their times. Each item is one group, and
   * each stored channel is in exactly one group. A write holds all or none of the
   * channels of a group. Without it, the channels of the writer share one time, and a
   * write can hold some of them.
   */
  timeGroups: channel.paramsZ.array().optional(),
  /**
   * timeOf names a stored channel whose stamps the samples take. Use it to add data to
   * times that are already stored. Each write holds `time`, and the Core refuses a
   * write with a time at which that channel has no stored sample. While the disk of the
   * Core is full, a write fails with a DiskFullError.
   */
  timeOf: channel.lookupZ.optional(),
  /**
   * unit is the unit that the samples are in, such as "psi": see {@link UnitParams}. It
   * wins over the unit of a series. A channel that it does not name takes samples in
   * its own unit, and a write of a series in another unit fails. The unit does not
   * change that of the channel: a read converts the samples.
   */
  unit: unitParamsZ.optional(),
});

/** Zod schema for {@link WriterConfig}. A bare channel list parses as a config. */
export const writerConfigZ = intermediateWriterConfigZ.or(
  channel.paramsZ.transform((channels) =>
    intermediateWriterConfigZ.parse({ channels }),
  ),
);

/** Config for a writer. Pass it to `client.openWriter`. */
export type WriterConfig = z.input<typeof writerConfigZ>;

const reqZ = z.object({
  command: z.enum(WriterCommand),
  config: netWriterConfigZ.optional(),
  frame: frameZ.optional(),
  buffer: z.instanceof(Uint8Array).optional(),
});

export interface WriteRequest extends z.input<typeof reqZ> {}

const resZ = z.object({
  command: z.enum(WriterCommand),
  end: TimeStamp.z,
  err: errors.payloadZ.optional(),
  authorized: z.boolean(),
  unsaved: z.boolean().default(false),
  // The keys that the time of the channels is under, in the reply to an open.
  clocks: channel.keyZ.array().nullish(),
  // The key of the control subject of the writer, in the reply to an open.
  subjectKey: z.string().optional(),
});

/** The result of a commit. */
export interface CommitResult {
  /**
   * The end of the committed time range. Zero if the commit lacked control or if the
   * writer writes only virtual channels.
   */
  end: TimeStamp;
  /**
   * False if the writer lacked control of a channel with samples to commit, or if the
   * Core refused a write since the last commit. Each refused write is reported at one
   * commit only. The writer stays open so that it can regain control.
   */
  authorized: boolean;
  /**
   * True if the Core streamed a write since the last commit and did not save it,
   * because its disk was full. Each such write is reported at one commit only. The
   * writer saves again once the disk has room.
   */
  unsaved: boolean;
}

const authorityParamsZ = z
  .tuple([
    z.union([
      channel.payloadZ.transform((p) => util.keyOf("channel", p)),
      z.map(channel.lookupZ, control.authorityZ),
      z.record(channel.lookupZ, control.authorityZ),
      channel.lookupZ,
      control.authorityZ,
    ]),
    control.authorityZ.optional(),
  ])
  .transform(([value, authority]) => {
    if (value instanceof Map)
      return { channels: [...value.keys()], authorities: [...value.values()] };
    if (z.validate(control.authorityZ, value))
      return { channels: [], authorities: [value] };
    if (z.validate(channel.lookupZ, value)) {
      if (authority == null)
        throw new Error(
          "authority is required when setting authority for a single channel",
        );
      return { channels: [value], authorities: [authority] };
    }
    return { properties: Object.keys(value), authorities: Object.values(value) };
  });

/**
 * Arguments to `Writer.setAuthority`: one authority for every channel, one channel and
 * its authority, or a map or a record of channel to authority. A record makes each key
 * a string, so a key that is also the name of another channel of the writer needs a
 * map.
 */
export type AuthorityParams = z.input<typeof authorityParamsZ>;

interface Response extends z.infer<typeof resZ> {}

type EndHandler = (err: Error) => void;

// A handler that throws stops neither the writer nor the other handlers.
const callEndHandler = (handler: EndHandler, err: Error): void => {
  try {
    handler(err);
  } catch (e) {
    console.error(e);
  }
};

// A call that waits for the answer to its command.
interface Waiting {
  command: WriterCommand;
  resolve: (res: Response) => void;
  reject: (err: Error) => void;
}

/**
 * Writes telemetry to a set of channels in time order. Open one with
 * `client.openWriter`, never directly. Prefer the client's write method unless the
 * volume warrants the streaming protocol.
 *
 * Opening fails when a given start overlaps existing telemetry on any of the channels.
 * Without a start, an overlap fails the first write. `write` is asynchronous, so a
 * failure surfaces on a later call: once the writer holds an error, every later write
 * and commit throws it, and the writer must be opened again. `commit` blocks until the
 * cluster has the frames written since the last commit, and may be called repeatedly.
 * `onEnd` reports the error with no call. Declare the writer with `await using`, or
 * close it in a `finally` block, to release resources; close throws any accumulated
 * error.
 */
export class Writer {
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implementAsync(this);
  }

  private readonly stream: Stream<typeof reqZ, typeof resZ>;
  private readonly adapter: WriteAdapter;
  private openedSubjectKey = "";
  // The calls that wait, in the order of their requests. The Core answers in order.
  private waiting: Waiting[] = [];
  private readonly endHandlers = new Set<EndHandler>();
  // Resolves once the stream gives no more replies.
  private readonly reads: Promise<void>;
  // Why the writer takes no more calls, or null while it is open.
  private endErr: Error | null = null;
  private closing = false;

  private constructor(stream: Stream<typeof reqZ, typeof resZ>, adapter: WriteAdapter) {
    this.stream = stream;
    this.adapter = adapter;
    this.reads = this.read();
  }

  static async _open(
    retrieveChannels: ChannelRetriever,
    client: WebSocketClient,
    config: WriterConfig,
  ): Promise<Writer> {
    const cfg = zod.parse(writerConfigZ, config);
    const adapter = await WriteAdapter.open(
      inProject(retrieveChannels, cfg.project),
      cfg.channels,
    );
    client = client.withCodec(new WSWriterCodec(adapter.codec));
    const [timeGroups, timeOf, units] = await Promise.all([
      cfg.timeGroups == null
        ? undefined
        : Promise.all(cfg.timeGroups.map(async (g) => await adapter.adaptParams(g))),
      cfg.timeOf == null ? [] : adapter.adaptParams(cfg.timeOf),
      cfg.unit == null ? undefined : adapter.adaptUnits(cfg.unit),
    ]);
    const stream = await client.stream("/frame/write", reqZ, resZ);
    const writer = new Writer(stream, adapter);
    const { clocks, subjectKey } = await writer.execute({
      command: WriterCommand.Open,
      config: { ...cfg, keys: adapter.keys, timeGroups, timeOf: timeOf[0], units },
    });
    adapter.setClocks(clocks ?? [], timeGroups);
    writer.openedSubjectKey = subjectKey ?? "";
    return writer;
  }

  /**
   * The key that the Core made for the control subject of the writer. The writer holds
   * a channel when the subject in the control state of the channel has this key.
   */
  get subjectKey(): string {
    return this.openedSubjectKey;
  }

  async write(
    channel: channel.Lookup | channel.Payload,
    data: CrudeSamples,
  ): Promise<void>;
  async write(
    channel: (channel.Lookup | channel.Payload)[],
    data: CrudeSamples[],
  ): Promise<void>;
  async write(
    frame: CrudeFrame | Record<channel.Key | channel.Name, CrudeSamples>,
  ): Promise<void>;
  async write(
    channelsOrData:
      channel.Params | Record<channel.Key | channel.Name, CrudeSamples> | CrudeFrame,
    series?: CrudeSamples | CrudeSamples[],
  ): Promise<void>;

  /**
   * Writes data to the channels of the writer.
   *
   * @param channelsOrData - A channel, its key, or its name, or a list of them, with
   * their data in `series`. Otherwise, a frame or a record of channel keys or names to
   * series. `time` holds the time of the samples, and is never a channel. The data must
   * follow these rules:
   *
   *    1. A write of stored channels holds `time`, unless the writer opened with
   *       arrivalTimed. Then no write holds it.
   *    2. `time` and each channel have the same number of samples.
   *    3. The values of `time` increase from sample to sample and from write to write.
   *
   * An array holds many samples, one for each item. A Uint8Array for a bytes channel
   * and an object for a json channel are each one sample. To write one json sample that
   * is an array, wrap it in a list: `[[1, 2]]`. A json value that `at` or `latest`
   * returns can be an array, so write it back as `[value]`.
   *
   * @param series - The data of the channels in channelsOrData, when it holds channels.
   * @throws {ValidationError} if `time` is the time of no channel in the write.
   * @throws {ValidationError} if the data of a channel is a frame, or an object for a
   * channel that is not json.
   * @throws {WriterClosedError} if the writer was closed, by the caller or the Core,
   * before the write.
   * @throws if the writer has accumulated an error. Once write throws, all subsequent
   * calls to write and commit will also throw, and the writer must be closed and
   * re-opened to continue writing.
   */
  async write(
    channelsOrData:
      channel.Params | Record<channel.Key | channel.Name, CrudeSamples> | CrudeFrame,
    series?: CrudeSamples | CrudeSamples[],
  ): Promise<void> {
    if (this.endErr != null) throw this.endErr;
    const frame = await this.adapter.adapt(channelsOrData, series);
    try {
      await this.stream.send({
        command: WriterCommand.Write,
        frame: frame.toPayload(),
      });
    } catch (err) {
      throw await this.sendError(err);
    }
  }

  async setAuthority(
    value: AuthorityParams[0],
    authority?: AuthorityParams[1],
  ): Promise<void> {
    if (this.endErr != null) throw this.endErr;
    const parsed = zod.parse(authorityParamsZ, [value, authority], {
      label: "authority params",
    });
    const channels =
      parsed.properties != null
        ? this.adapter.recordLookups(parsed.properties)
        : parsed.channels;
    const config = {
      keys: await this.adapter.adaptParams(channels),
      authorities: parsed.authorities,
    };
    await this.execute({ command: WriterCommand.SetAuthority, config });
  }

  /**
   * Commits the written frames to the database, and returns once every commit of the
   * writer is on the disk of the Core, auto commits included.
   * @returns the end of the committed time range. Zero if the commit lacked control or
   * the writer writes only virtual channels. Use `commitResult` to learn whether the
   * Core refused data.
   * @throws if the commit fails or any previous writer method has thrown. Once commit
   * throws, the writer must be closed and re-opened to continue use.
   */
  async commit(): Promise<TimeStamp> {
    return (await this.commitResult()).end;
  }

  /**
   * Commits like `commit`, and also reports whether the Core refused data.
   * @returns the result of the commit.
   * @throws {WriterClosedError} if the writer was closed, by the caller or the Core,
   * before the commit.
   * @throws {EOF} if the Core ends the stream during the commit.
   * @throws {ValidationError} if the Core rejects the commit.
   */
  async commitResult(): Promise<CommitResult> {
    if (this.endErr != null) throw this.endErr;
    const { end, authorized, unsaved } = await this.execute({
      command: WriterCommand.Commit,
    });
    return { end, authorized, unsaved };
  }

  /**
   * Calls the handler once when the writer ends and nobody closed it: the Core refused
   * a request or ended the stream, or the connection dropped. The handler gets the
   * error that later calls throw. When the writer ended before, the call is immediate.
   * @returns a function that removes the handler.
   */
  onEnd(handler: EndHandler): destructor.Destructor {
    if (this.closing) return () => {};
    if (this.endErr != null) {
      callEndHandler(handler, this.endErr);
      return () => {};
    }
    this.endHandlers.add(handler);
    return () => this.endHandlers.delete(handler);
  }

  /**
   * Closes the writer, raising any accumulated error encountered during operation.
   * A writer MUST be closed after use: declare it with `await using`, or close it in a
   * `finally` block. Closing a closed writer raises the same error again, or nothing.
   * Samples that no commit stored are lost, with no error.
   */
  async close(): Promise<void> {
    this.closing = true;
    this.stream.closeSend();
    const err = this.endErr ?? (await this.waitForEnd());
    if (!WriterClosedError.matches(err)) throw err;
  }

  private async execute(req: WriteRequest): Promise<Response> {
    return await new Promise((resolve, reject) => {
      const call: Waiting = { command: req.command, resolve, reject };
      this.waiting.push(call);
      this.stream.send(req).catch(async (err: unknown) => {
        // The request never left, so the end of the stream does not interrupt it.
        this.waiting = this.waiting.filter((other) => other !== call);
        const e = await this.sendError(err);
        this.end(e);
        reject(e);
      });
    });
  }

  // Reads each reply until the stream ends or the Core reports an error, so no call
  // reads the stream itself.
  private async read(): Promise<void> {
    while (true) {
      let res: Response;
      try {
        res = await this.stream.receive();
      } catch (err) {
        const e = errors.fromUnknown(err);
        // A stream that ends with no error ends the writer as a close does.
        const isClose = EOF.matches(e) && this.waiting.length === 0;
        return this.end(isClose ? new WriterClosedError() : e);
      }
      const err = errors.decode(res.err);
      if (err != null) return this.end(err);
      const i = this.waiting.findIndex(({ command }) => command === res.command);
      if (i >= 0) this.waiting.splice(i, 1)[0].resolve(res);
    }
  }

  // A send that throws EOF does not know why the stream ended. The last reply does.
  private async sendError(err: unknown): Promise<Error> {
    if (this.endErr != null) return this.endErr;
    return EOF.matches(err) ? await this.waitForEnd() : errors.fromUnknown(err);
  }

  private async waitForEnd(): Promise<Error> {
    await this.reads;
    return this.endErr ?? new WriterClosedError();
  }

  private end(err: Error): void {
    if (this.endErr != null) return;
    this.endErr = err;
    this.stream.closeSend();
    this.waiting.splice(0).forEach(({ reject }) => reject(err));
    const handlers = this.closing ? [] : [...this.endHandlers];
    this.endHandlers.clear();
    handlers.forEach((handler) => callEndHandler(handler, err));
  }
}

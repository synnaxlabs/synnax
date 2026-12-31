// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference lib="esnext.disposable" preserve="true" />

import { EOF, type Stream, type WebSocketClient } from "@synnaxlabs/freighter";
import { array, disposable, errors, Rate, TimeRange, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import {
  type ChannelRetriever,
  inProject,
  ReadAdapter,
  type ReadUnitOptions,
  unitParamsZ,
} from "@/framer/adapter";
import { createStreamerCodec } from "@/framer/codec";
import { Frame, frameZ, seriesFromPayload } from "@/framer/frame";
import { StreamProxy } from "@/framer/streamProxy";
import { unitSelectionZ } from "@/framer/types.gen";

const reqZ = z.object({
  keys: z.number().array(),
  untimedKeys: z.number().array().optional(),
  downsampleFactor: z.uint32(),
  throttleRate: Rate.z.optional(),
  excludeGroups: z.uint32().array().optional(),
  ackRequested: z.boolean().optional(),
  missedRequested: z.boolean().optional(),
  units: unitSelectionZ.optional(),
});

/** A request that opens or updates a streamer on the Core. */
export interface StreamerRequest extends z.infer<typeof reqZ> {}

const resZ = z.object({
  frame: frameZ,
  /** Marks the empty response that answers a request with ackRequested set. */
  ack: z.boolean().optional(),
  /**
   * Marks the empty response the Core sends after it drops frames for the streamer or
   * after the caller's access changes.
   */
  missed: z.boolean().optional(),
  /** Maps each channel that lost samples in a missed marker to their time range. */
  missedRanges: z
    .record(z.string(), TimeRange.z)
    .transform(
      (ranges) => new Map(Object.entries(ranges).map(([key, tr]) => [Number(key), tr])),
    )
    .optional(),
});

/**
 * A response from the Core to a streamer: a frame of telemetry, an ack, or a missed
 * marker.
 */
export interface StreamerResponse extends z.infer<typeof resZ> {}

const intermediateStreamerConfigZ = channel.projectOptionsZ.extend({
  /** The channels to stream data from. Can be channel keys, names, or payloads. */
  channels: channel.paramsZ,
  /** Optional factor to downsample the data by. Defaults to 1 (no downsampling). */
  downsampleFactor: z.uint32().default(1),
  /**
   * The highest rate, in Hz, at which the Core sends data to the client. Each send
   * holds at most one frame of written samples and one frame of calculated samples.
   * Defaults to 0 (no throttling).
   */
  throttleRate: Rate.z.default(new Rate(0)),
  /** excludeGroups sets writer group IDs whose frames should be filtered out by the
   Core. Used for telemetry bypass deduplication. */
  excludeGroups: z.uint32().array().default([]),
  /**
   * The keys among the channels whose samples the stream sends with no time. Every
   * other channel's samples come with the time series of their clock.
   */
  untimedKeys: channel.keyZ.array().default([]),
  /**
   * The unit to get the samples in. See {@link ReadUnitOptions}. A channel keeps its
   * unit for as long as the stream has it.
   */
  unit: unitParamsZ.optional(),
});

/** Zod schema for {@link StreamerConfig}. A bare channel list parses as a config. */
export const streamerConfigZ = intermediateStreamerConfigZ.or(
  channel.paramsZ.transform((channels) =>
    intermediateStreamerConfigZ.parse({ channels }),
  ),
);

/** Callbacks a streamer config can carry beside its schema fields. */
export interface StreamerCallbacks {
  /**
   * Called when the streamer misses changes, because the Core dropped frames when the
   * streamer fell behind or because the caller's access changed. The missed changes
   * never arrive, so state built from the stream must be read again. Called once for
   * each run of drops, and once each time the Core finds that the access changed, which
   * can cover several access changes. The stream continues. Defaults to a warning with
   * console.warn.
   * @param ranges - Maps each channel that lost samples to their time range. The zero
   * range means the time of the lost samples is unknown. Undefined when the Core sends
   * no ranges.
   */
  onMissed?: MissedHandler;
}

/** Receives a missed marker. See {@link StreamerCallbacks.onMissed}. */
export type MissedHandler = (ranges?: Map<channel.Key, TimeRange>) => void;

const warnMissed: MissedHandler = () =>
  console.warn(
    "The streamer missed changes because it fell behind or because the caller's " +
      "access changed. If it fell behind, read faster or stream fewer channels.",
  );

/** Config for a streamer. Pass it to `client.openStreamer`. */
export type StreamerConfig =
  | (z.input<typeof intermediateStreamerConfigZ> & StreamerCallbacks & ReadUnitOptions)
  | z.input<typeof channel.paramsZ>;

/** Options for {@link Streamer.update}. */
export interface StreamerUpdateOptions {
  /**
   * Resolves the update only once the Core streams the new channels, so a write issued
   * after it is delivered. Frames must be read concurrently, or the update never
   * resolves. Cores that predate the ack never send one, so only set this against a
   * Core that supports it.
   */
  waitForAck?: boolean;
  /**
   * The keys among the channels whose samples the stream sends with no time. Defaults
   * to none.
   */
  untimedKeys?: channel.Key[];
  /**
   * The keys among the channels that take the unit that they have now. Any other
   * channel that the stream had keeps the unit that it came in.
   */
  renewedUnits?: channel.Key[];
}

/**
 * Streams frames of telemetry from a Synnax cluster in real time. Open one with the
 * client's openStreamer method, never directly. Read frames with `read` or by
 * iterating the streamer. A `break` leaves the streamer open, so a later loop or `read`
 * continues with the next frame. Declare it with `using` or close it in a `finally`
 * block to free its resources.
 *
 * @see https://docs.synnaxlabs.com/reference/client/stream-data
 */
export interface Streamer
  extends AsyncIterator<Frame>, AsyncIterable<Frame>, Disposable, AsyncDisposable {
  /** The keys of the channels currently being streamed from. */
  keys: channel.Key[];
  /**
   * Replaces the list of channels being streamed from.
   * @param options - Set waitForAck to resolve only once the Core streams the channels.
   * @throws the error of the concurrent read when the stream fails before the ack, or
   * EOF when the streamer closes first.
   */
  update: (channels: channel.Params, options?: StreamerUpdateOptions) => Promise<void>;
  /** Close the streamer and free all associated resources. */
  close: () => void;
  /**
   * Read the next frame of telemetry.
   * @throws {Unreachable} if the stream receives no keep-alive that the Core sent
   * within the client's keep-alive timeout, even while frames arrive.
   * @throws {UnexpectedError} if the Core sends an ack that answers no update.
   */
  read: () => Promise<Frame>;
}

/** A function that opens a streamer. */
export interface StreamOpener {
  (config: StreamerConfig): Promise<Streamer>;
}

/**
 * Creates a function that opens streamers with the given channel resolver and client.
 * @param retrieveChannels - Resolves channel params to payloads for the codec
 * @param client - The WebSocket client to use for streaming
 * @returns A function that opens streamers with the given configuration
 */
export const createStreamOpener =
  (retrieveChannels: ChannelRetriever, client: WebSocketClient): StreamOpener =>
  async (config) => {
    const cfg = zod.parse(streamerConfigZ, config, { label: "streamer config" });
    const adapter = await ReadAdapter.open(
      inProject(retrieveChannels, cfg.project),
      cfg.channels,
      cfg.unit,
    );
    client = client.withCodec(createStreamerCodec(adapter.codec));
    const stream = await client.stream("/frame/stream", reqZ, resZ);
    const onMissed =
      typeof config === "object" && "onMissed" in config ? config.onMissed : undefined;
    const streamer = new BaseStreamer(
      stream,
      adapter,
      cfg.downsampleFactor,
      cfg.throttleRate,
      cfg.excludeGroups,
      onMissed,
      cfg.untimedKeys,
    );
    await stream.send({
      keys: Array.from(adapter.keys),
      untimedKeys: cfg.untimedKeys,
      downsampleFactor: cfg.downsampleFactor,
      throttleRate: cfg.throttleRate,
      excludeGroups: cfg.excludeGroups,
      missedRequested: true,
      units: adapter.takeUnits(),
    });
    try {
      await stream.receive();
    } catch (e) {
      streamer.close();
      throw errors.fromUnknown(e);
    }
    return streamer;
  };

/**
 * Opens a new streamer with the given configuration.
 * @param retrieveChannels - Resolves channel params to payloads for the codec
 * @param client - The WebSocket client to use for streaming
 * @returns A promise that resolves to a new streamer
 */
export const openStreamer = async (
  retrieveChannels: ChannelRetriever,
  client: WebSocketClient,
  config: StreamerConfig,
): Promise<Streamer> => await createStreamOpener(retrieveChannels, client)(config);

class BaseStreamer implements Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  private readonly stream: StreamProxy<typeof reqZ, typeof resZ>;
  private readonly adapter: ReadAdapter;
  private readonly downsampleFactor: number;
  private readonly throttleRate: Rate;
  private readonly excludeGroups: number[];
  private readonly onMissed: MissedHandler;
  private untimedKeys: channel.Key[];
  // Updates waiting on an ack, oldest first. The Core acks in request order.
  private readonly pendingAcks: PromiseWithResolvers<void>[] = [];
  private failure?: Error;

  constructor(
    stream: Stream<typeof reqZ, typeof resZ>,
    adapter: ReadAdapter,
    downsampleFactor: number = 1,
    throttleRate: Rate = new Rate(0),
    excludeGroups: number[] = [],
    onMissed: MissedHandler = warnMissed,
    untimedKeys: channel.Key[] = [],
  ) {
    this.stream = new StreamProxy("Streamer", stream);
    this.adapter = adapter;
    this.downsampleFactor = downsampleFactor;
    this.throttleRate = throttleRate;
    this.excludeGroups = excludeGroups;
    this.onMissed = onMissed;
    this.untimedKeys = untimedKeys;
  }

  get keys(): channel.Key[] {
    return Array.from(this.adapter.keys);
  }

  async next(): Promise<IteratorResult<Frame, any>> {
    try {
      const frame = await this.read();
      return { done: false, value: frame };
    } catch (err) {
      if (EOF.matches(err)) return { done: true, value: undefined };
      throw errors.fromUnknown(err);
    }
  }

  async read(): Promise<Frame> {
    while (true) {
      let res: z.infer<typeof resZ>;
      try {
        res = await this.stream.receive();
      } catch (e) {
        const err = errors.fromUnknown(e);
        this.failure = err;
        this.pendingAcks.splice(0).forEach(({ reject }) => reject(err));
        throw err;
      }
      if (res.ack === true) {
        const ack = this.pendingAcks.shift();
        if (ack == null)
          throw new UnexpectedError("received an ack with no pending update");
        ack.resolve();
        continue;
      }
      if (res.missed === true) {
        this.onMissed(res.missedRanges);
        continue;
      }
      const { keys, series } = res.frame;
      const frame = new Frame(keys, series.map(seriesFromPayload));
      await this.adapter.learnUnits(frame);
      return this.adapter.adapt(frame);
    }
  }

  async update(
    channels: channel.Params,
    {
      waitForAck = false,
      untimedKeys = [],
      renewedUnits = [],
    }: StreamerUpdateOptions = {},
  ): Promise<void> {
    const hasChanged = await this.adapter.update(channels, renewedUnits);
    // A read that failed while the channels resolved left no reader for the ack.
    if (this.failure != null) throw this.failure;
    const untimedChanged = !array.equalAsSets(untimedKeys, this.untimedKeys);
    if (!hasChanged && !untimedChanged && !waitForAck) return;
    this.untimedKeys = untimedKeys;
    this.adapter.advance();
    const sent = this.stream.send({
      keys: Array.from(this.adapter.keys),
      untimedKeys,
      downsampleFactor: this.downsampleFactor,
      throttleRate: this.throttleRate,
      excludeGroups: this.excludeGroups,
      ackRequested: waitForAck,
      units: this.adapter.takeUnits(),
    });
    if (!waitForAck) return await sent;
    // Queued before send can wait, so a read that fails meanwhile rejects it.
    const ack = Promise.withResolvers<void>();
    this.pendingAcks.push(ack);
    const unsent = sent.catch((err: unknown) => {
      const i = this.pendingAcks.indexOf(ack);
      if (i !== -1) this.pendingAcks.splice(i, 1);
      throw errors.fromUnknown(err);
    });
    await Promise.all([unsent, ack.promise]);
  }

  close(): void {
    // Rejected updates stay queued, so the acks the Core already owes still find them.
    this.pendingAcks.forEach(({ reject }) => reject(new EOF()));
    this.stream.closeSend();
  }

  [Symbol.asyncIterator](): AsyncIterator<Frame, any, undefined> {
    return this;
  }
}

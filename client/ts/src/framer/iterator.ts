// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, type Stream, type WebSocketClient } from "@synnaxlabs/freighter";
import {
  type CrudeTimeRange,
  type CrudeTimeSpan,
  type CrudeTimeStamp,
  disposable,
  errors,
  reductionZ,
  TimeRange,
  TimeSpan,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { type ChannelRetriever, ReadAdapter, scopeAlignments } from "@/framer/adapter";
import type { ClockReader } from "@/framer/clockAccess";
import { createIteratorCodec } from "@/framer/codec";
import { Frame, frameZ, seriesFromPayload } from "@/framer/frame";
import { StreamProxy } from "@/framer/streamProxy";
import { IteratorCommand, IteratorResponseVariant } from "@/framer/types.gen";

/** Span that makes an iterator step by its chunk size instead of a fixed duration. */
export const AUTO_SPAN = new TimeSpan(-1);

export const iteratorReqZ = z.object({
  command: z.enum(IteratorCommand),
  span: TimeSpan.z.optional(),
  bounds: TimeRange.z.optional(),
  stamp: TimeStamp.z.optional(),
  keys: channel.keyZ.array().optional(),
  chunkSize: z.number().optional(),
  contiguous: z.boolean().optional(),
  reduction: reductionZ.optional(),
});

export interface IteratorRequest extends z.infer<typeof iteratorReqZ> {}

export const iteratorResZ = z.object({
  variant: z.enum(IteratorResponseVariant),
  ack: z.boolean(),
  command: z.enum(IteratorCommand),
  error: errors.payloadZ.optional().nullable(),
  frame: frameZ.optional(),
});

export interface IteratorResponse extends z.infer<typeof iteratorResZ> {}

export const iteratorConfigZ = z.object({
  /** chunkSize is the maximum number of samples contained per channel in the frame
   * resulting from a call to next with {@link AUTO_SPAN}.
   */
  chunkSize: z.number().default(1e5),
  /**
   * reduction reduces the samples of each channel read. A stride keeps every factor-th
   * sample. A limit reduces each channel to about pointLimit points, and channels on
   * one index reduce over the same groups, so their reduced series share alignments.
   * Each reduced series carries its alignment multiple.
   */
  reduction: reductionZ.optional(),
});

/** Config for an iterator. Pass it to `client.openIterator`. */
export interface IteratorConfig extends z.input<typeof iteratorConfigZ> {}

/**
 * Iterates over a cluster's telemetry in time order. Open one with
 * `client.openIterator`, never directly. Suited to large ranges; to read between two
 * timestamps, use `client.read` instead.
 */
export class Iterator {
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implementAsync(this);
  }

  private readonly stream: StreamProxy<typeof iteratorReqZ, typeof iteratorResZ>;
  private readonly adapter: ReadAdapter;
  /**
   * The frame that the last call read. The alignments of a calculated channel compare
   * only inside one frame.
   */
  value: Frame;

  private constructor(
    stream: Stream<typeof iteratorReqZ, typeof iteratorResZ>,
    adapter: ReadAdapter,
  ) {
    this.stream = new StreamProxy("Iterator", stream);
    this.value = new Frame();
    this.adapter = adapter;
  }

  /**
   * Opens the iterator, configuring it to iterate over the telemetry in the channels
   * with the given keys within the provided time range.
   * @param retrieveChannels - Resolves channel names to keys and data types.
   * @param client - The stream client allowing streaming of iterated data.
   * @param readClock - Asks the Core to read a clock.
   * @param opts - See {@link IteratorConfig}.
   */
  static async _open(
    tr: CrudeTimeRange,
    channels: channel.Params,
    retrieveChannels: ChannelRetriever,
    client: WebSocketClient,
    readClock: ClockReader,
    opts: IteratorConfig = {},
  ): Promise<Iterator> {
    const cfg = zod.parse(iteratorConfigZ, opts, { label: "iterator config" });
    const adapter = await ReadAdapter.open(retrieveChannels, channels, readClock);
    client = client.withCodec(createIteratorCodec(adapter.codec));
    const stream = await client.stream("/frame/iterate", iteratorReqZ, iteratorResZ);
    const iter = new Iterator(stream, adapter);
    await iter.execute({
      command: IteratorCommand.Open,
      keys: Array.from(adapter.keys),
      bounds: new TimeRange(tr),
      chunkSize: cfg.chunkSize,
      contiguous: true,
      reduction: cfg.reduction,
    });
    return iter;
  }

  /**
   * Reads the next time span of telemetry for each channel in the iterator.
   * @param span - The time span to read. A negative span is equivalent to calling prev
   * with the absolute value of the span. With AUTO_SPAN, the iterator picks the span,
   * which reads a whole range efficiently.
   * @returns false if a segment satisfying the request can't be found for a particular
   * channel or the iterator has accumulated an error.
   */
  async next(span: CrudeTimeSpan = AUTO_SPAN): Promise<boolean> {
    return await this.execute({
      command: IteratorCommand.Next,
      span: new TimeSpan(span),
    });
  }

  /**
   * Reads the previous time span of telemetry for each channel in the iterator.
   * @param span - The time span to read. A negative span is equivalent to calling next
   * with the absolute value of the span. With AUTO_SPAN, the iterator picks the span,
   * which reads a whole range efficiently.
   * @returns false if a segment satisfying the request can't be found for a particular
   * channel or the iterator has accumulated an error.
   */
  async prev(span: CrudeTimeSpan = AUTO_SPAN): Promise<boolean> {
    return await this.execute({
      command: IteratorCommand.Prev,
      span: new TimeSpan(span),
    });
  }

  /**
   * Seeks the iterator to the first segment in the time range, but does not read it.
   * Also invalidates the iterator. The iterator will not be considered valid until a
   * call to next or prev.
   * @returns false if the iterator is not pointing to a valid segment for a particular
   * channel or has accumulated an error.
   */
  async seekFirst(): Promise<boolean> {
    return await this.execute({ command: IteratorCommand.SeekFirst });
  }

  /** Seeks the iterator to the last segment in the time range, but does not read it.
   * Also invalidates the iterator. The iterator will not be considered valid
   * until a call to next or prev.
   *
   * @returns false if the iterator is not pointing to a valid segment for a particular
   * channel or has accumulated an error.
   */
  async seekLast(): Promise<boolean> {
    return await this.execute({ command: IteratorCommand.SeekLast });
  }

  /**
   * Seeks the iterator to the first segment whose start is less than or equal to the
   * provided timestamp. Also invalidates the iterator. The iterator will not be
   * considered valid until a call to next or prev.
   * @returns false if the iterator is not pointing to a valid segment for a particular
   * channel or has accumulated an error.
   */
  async seekLE(stamp: CrudeTimeStamp): Promise<boolean> {
    return await this.execute({
      command: IteratorCommand.SeekLE,
      stamp: new TimeStamp(stamp),
    });
  }

  /**
   * Seeks the iterator to the first segment whose start is greater than or equal to the
   * provided timestamp. Also invalidates the iterator. The iterator will not be
   * considered valid until a call to next or prev.
   * @returns false if the iterator is not pointing to a valid segment for a particular
   * channel or has accumulated an error.
   */
  async seekGE(stamp: CrudeTimeStamp): Promise<boolean> {
    return await this.execute({
      command: IteratorCommand.SeekGE,
      stamp: new TimeStamp(stamp),
    });
  }

  /**
   * Seeks each channel to its last video keyframe at or before the provided timestamp,
   * so that a call to next reads frames that decode up to it. Also invalidates the
   * iterator. The iterator will not be considered valid until a call to next or prev.
   * Open the iterator on video channels only: close throws the error of any other
   * channel, an index included, unless another seek clears it.
   * @param stamp - The time to show a frame of.
   * @returns false if no channel holds such a keyframe with every frame from it to the
   * timestamp.
   */
  async seekKeyframe(stamp: CrudeTimeStamp): Promise<boolean> {
    return await this.execute({
      command: IteratorCommand.SeekKeyframe,
      stamp: new TimeStamp(stamp),
    });
  }

  /**
   * @returns true if the iterator value contains a valid segment, and false otherwise.
   * valid most commonly returns false when the iterator is exhausted or has accumulated
   * an error.
   */
  async valid(): Promise<boolean> {
    return await this.execute({ command: IteratorCommand.Valid });
  }

  /**
   * Closes the iterator. An iterator MUST be closed after use: declare it with
   * `await using`, or close it in a `finally` block. If the iterator is not closed, it
   * may leak resources.
   * @throws the error that stopped the iterator, if a read failed.
   */
  async close(): Promise<void> {
    await this.stream.closeAndAck();
  }

  [Symbol.asyncIterator](): AsyncIterator<Frame, any, undefined> {
    return new IteratorIterator(this);
  }

  private async execute(request: IteratorRequest): Promise<boolean> {
    try {
      await this.stream.send(request);
    } catch (err) {
      // An EOF means the Core closed the stream, and receive reports why.
      if (!EOF.matches(err)) throw errors.fromUnknown(err);
    }
    this.value = new Frame();
    while (true) {
      const res = await this.stream.receive();
      if (res.variant === IteratorResponseVariant.Ack) return res.ack;
      if (res.frame == null) continue;
      const { keys } = res.frame;
      const series = res.frame.series.map(seriesFromPayload);
      scopeAlignments(series);
      this.value.push(await this.adapter.adaptStored(new Frame(keys, series)));
    }
  }
}

class IteratorIterator implements AsyncIterator<Frame> {
  private readonly iter: Iterator;
  private open: boolean = false;

  constructor(iter: Iterator) {
    this.iter = iter;
  }

  async next(): Promise<IteratorResult<Frame, any>> {
    try {
      let ok = true;
      if (!this.open) {
        if (!(await this.iter.seekFirst())) ok = false;
        this.open = true;
      }
      if (!(await this.iter.next())) ok = false;
      if (!ok) await this.iter.close();
      return { done: !ok, value: this.iter.value };
    } catch (e) {
      await this.iter.close();
      throw errors.fromUnknown(e);
    }
  }
}

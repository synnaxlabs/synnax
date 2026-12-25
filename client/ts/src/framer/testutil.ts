// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF } from "@synnaxlabs/freighter";
import { DataType, type errors, TimeRange, TimeStamp } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { Codec } from "@/framer/codec";
import { Frame, type Payload } from "@/framer/frame";
import { WriterCommand } from "@/framer/types.gen";
import type { WriteRequest } from "@/framer/writer";

export { addTime } from "@/framer/frame";

export const createKeys = (n: number): channel.Key[] =>
  Array.from({ length: n }, (_, i) => i + 1);

interface PayloadOptions {
  /** Base alignment for every series in the frame. */
  alignment?: bigint;
  /** Give every series a distinct time range and alignment, defeating the codec's
   * equal-props fast paths. */
  varied?: boolean;
}

/** Builds a frame payload with one float32 series per key. */
export const createPayload = (
  keys: channel.Key[],
  samplesPerChannel: number,
  { alignment = 0n, varied = false }: PayloadOptions = {},
): Payload => {
  const data = new Float32Array(samplesPerChannel);
  for (let i = 0; i < data.length; i++) data[i] = i;
  return {
    keys: [...keys],
    series: keys.map((_, i) => ({
      dataType: DataType.FLOAT32,
      data: data.buffer.slice(0),
      alignment: varied ? alignment + BigInt(i) : alignment,
      timeRange: varied ? new TimeRange(i * 1000, (i + 1) * 1000) : TimeRange.ZERO,
    })),
  };
};

/** Builds a sequence of frames with monotonically increasing alignments, the shape
 * the streaming run loop ingests in steady state. */
export const createSequence = (
  keys: channel.Key[],
  samplesPerChannel: number,
  count: number,
): Frame[] =>
  Array.from(
    { length: count },
    (_, i) =>
      new Frame(
        createPayload(keys, samplesPerChannel, {
          alignment: BigInt(i * samplesPerChannel),
        }),
      ),
  );

export const createCodec = (keys: channel.Key[]): Codec =>
  new Codec(
    keys,
    keys.map(() => DataType.FLOAT32),
  );

/**
 * @returns the payload encoded after the first frame of its state, which codec has
 * decoded, so a benchmark measures the frame that a stream sends most.
 */
export const steady = (codec: Codec, payload: Payload | Frame): Uint8Array => {
  codec.decode(codec.encode(payload));
  return codec.encode(payload);
};

/** The parts of a reply that a spec sets. The rest is a commit in control. */
interface WriterReply {
  command: WriterCommand;
  end?: TimeStamp;
  clocks?: channel.Key[] | null;
  err?: errors.Payload;
  unsaved?: boolean;
}

/**
 * The stream of a writer with no Core behind it. It answers each request but a write,
 * and a receive waits for the next reply until the spec or the writer ends the stream.
 */
export class MockWriterStream {
  /** Makes each send fail, as one that finds the socket closed. */
  socketClosed = false;
  private readonly answer: (req: WriteRequest) => Partial<WriterReply> | null;
  private readonly replies: unknown[] = [];
  private endErr: Error | null = null;
  private wake = Promise.withResolvers<void>();

  /**
   * @param answer - Returns what the answer to a request holds, or null to leave the
   * request without one.
   */
  constructor(answer: (req: WriteRequest) => Partial<WriterReply> | null = () => ({})) {
    this.answer = answer;
  }

  reply(reply: WriterReply): void {
    this.replies.push({
      end: TimeStamp.ZERO,
      authorized: true,
      unsaved: false,
      ...reply,
    });
    this.wake.resolve();
  }

  end(err: Error): void {
    this.endErr ??= err;
    this.wake.resolve();
  }

  async send(req: WriteRequest): Promise<void> {
    if (this.socketClosed) throw new EOF();
    const answer = this.answer(req);
    if (answer != null && req.command !== WriterCommand.Write)
      this.reply({ command: req.command, ...answer });
  }

  closeSend(): void {
    this.end(new EOF());
  }

  received(): boolean {
    return this.replies.length > 0 || this.endErr != null;
  }

  async receive(): Promise<unknown> {
    while (true) {
      if (this.replies.length > 0) return this.replies.shift();
      if (this.endErr != null) throw this.endErr;
      await this.wake.promise;
      this.wake = Promise.withResolvers<void>();
    }
  }
}

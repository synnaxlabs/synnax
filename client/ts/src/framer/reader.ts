// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileOptions, FileTransport } from "@synnaxlabs/freighter";
import {
  array,
  type CrudeTimeRange,
  errors,
  type Reduction,
  reductionZ,
  type StrideReduction,
  TimeRange,
} from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import { type ChannelRetriever, ReadAdapter, scopeAlignments } from "@/framer/adapter";
import type { ClockReader } from "@/framer/clockAccess";
import { Frame } from "@/framer/frame";

const READ_ENDPOINT = "/frame/read";
const FRAME_ENCODING = { contentType: "application/vnd.synnax.frame" };

const reqZ = z.object({
  keys: channel.keyZ.array(),
  untimedKeys: channel.keyZ.array().optional(),
  contiguous: z.boolean().optional(),
  timeRanges: TimeRange.z.array(),
  reduction: reductionZ.optional(),
  timestampsIncluded: z.boolean(),
  latest: z.number().optional(),
  earliest: z.number().optional(),
});

/** Options controlling how the Core resolves a read. */
export interface ReadOptions {
  /** Reduces the samples of each channel. A read without one keeps every sample. */
  reduction?: Reduction;
  /** Reads only the newest count of samples of each channel. */
  latest?: number;
  /** Reads only the oldest count of samples of each channel. */
  earliest?: number;
}

/** What a caller inside the client needs of the samples of a read. */
export interface ReadShape {
  /** Reads the samples with no time, for a caller that returns bare series. */
  untimed?: boolean;
  /**
   * Lets the Core number the samples of a calculation anew in each frame, so it sends
   * fewer series. The caller must pair samples with times inside one frame only.
   */
  contiguous?: boolean;
}

/** Options controlling how the Core resolves a CSV or TDMS read. */
export interface ReadFileOptions {
  /** Keeps every factor-th sample of each channel. */
  reduction?: StrideReduction;
  /** Reads only the newest count of rows. */
  latest?: number;
  /** Reads only the oldest count of rows. */
  earliest?: number;
}

/**
 * Reader pulls historical telemetry from the Core in a single request per read, letting
 * the Core encode the response in whichever format the caller asked for.
 */
export class Reader {
  private readonly retrieveChannels: ChannelRetriever;
  private readonly file: FileTransport;

  constructor(retrieveChannels: ChannelRetriever, file: FileTransport) {
    this.retrieveChannels = retrieveChannels;
    this.file = file;
  }

  /**
   * Reads every sample the given channels hold within tr.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The
   * samples of every range arrive in time order.
   * @param channels - the channels to read, by key or by name. A frame read by name is
   * keyed by name.
   * @param opts - see {@link ReadOptions}.
   * @param shape - see {@link ReadShape}.
   * @returns the samples as a frame.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not retrieve a channel.
   * @throws {UnexpectedError} if the response ends before the read completes.
   */
  async read(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts: ReadOptions = {},
    { untimed = false, contiguous = false }: ReadShape = {},
  ): Promise<Frame> {
    const adapter = await ReadAdapter.open(
      this.retrieveChannels,
      channels,
      untimed ? undefined : this.readClock,
    );
    const keys = Array.from(adapter.keys);
    const stream = await this.download(keys, tr, FRAME_ENCODING, false, opts, {
      untimedKeys: untimed ? keys : undefined,
      contiguous,
    });
    const frame = new Frame();
    for await (const record of readRecords(stream)) {
      const part = new Frame(adapter.codec.decode(record));
      if (contiguous) scopeAlignments(part.series);
      frame.push(part);
    }
    return await adapter.adaptStored(frame);
  }

  /** Reads no samples of a clock, to learn whether the caller may read it. */
  readonly readClock: ClockReader = async (clock) => {
    const stream = await this.download(
      [clock],
      TimeRange.ZERO,
      FRAME_ENCODING,
      false,
      {},
    );
    await Array.fromAsync(readRecords(stream));
  };

  /**
   * Reads every sample the given channels hold within tr as CSV text. The header names
   * a `time` column, then each channel. An index channel has no column of its own: its
   * timestamps are in the `time` column. Each row holds one timestamp, and a cell is
   * empty where its channel has no sample at that timestamp. A channel name or a
   * string, JSON, or bytes cell that a spreadsheet would run as a formula, such as `=x`
   * or `-flow`, has a `'` in front of it that the caller must remove. A cell that
   * starts with `'` gets one more `'` when formula text follows its `'` characters.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The CSV
   * has one header, then the rows of every range in time order.
   * @param channels - the channels to read, by key or by name.
   * @param opts - see {@link ReadFileOptions}.
   * @returns the CSV as a stream of bytes the caller pipes wherever it likes.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not retrieve a channel or its index.
   * @throws {ValidationError} if a channel has no clock.
   */
  async readCSV(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts: ReadFileOptions = {},
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.readFile(tr, channels, "CSV", opts);
  }

  /**
   * Reads every sample the given channels hold within tr as an NI TDMS file. The `time`
   * group holds a `time` channel with one timestamp per row, then the float channels,
   * which hold NaN where they have no sample. An index channel has no channel of its
   * own: its timestamps are in the `time` channel. Every other channel gets a group of
   * its own, holding the timestamps of its samples, then the samples.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The file
   * holds the samples of every range in time order.
   * @param channels - the channels to read, by key or by name.
   * @param opts - see {@link ReadFileOptions}.
   * @returns the TDMS file as a stream of bytes the caller pipes wherever it likes.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not retrieve a channel or its index.
   * @throws {ValidationError} if a channel has no clock.
   */
  async readTDMS(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts: ReadFileOptions = {},
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.readFile(tr, channels, "TDMS", opts);
  }

  private async readFile(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    encoding: FileOptions["encoding"],
    opts: ReadFileOptions,
  ): Promise<ReadableStream<Uint8Array>> {
    const payloads = await this.retrieveChannels(channel.lookups(channels));
    return await this.download(
      [...new Set(payloads.map((c) => c.key))],
      tr,
      encoding,
      true,
      opts,
    );
  }

  private async download(
    keys: channel.Key[],
    tr: CrudeTimeRange | CrudeTimeRange[],
    encoding: FileOptions["encoding"],
    timestampsIncluded: boolean,
    opts: ReadOptions,
    shape: Pick<z.input<typeof reqZ>, "untimedKeys" | "contiguous"> = {},
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.file.download(
      READ_ENDPOINT,
      {
        keys,
        ...shape,
        timeRanges: array.toArray(tr).map((t) => new TimeRange(t)),
        reduction: opts.reduction,
        timestampsIncluded,
        latest: opts.latest,
        earliest: opts.earliest,
      },
      reqZ,
      { encoding },
    );
  }
}

const HEADER_SIZE = 5;
const TERMINATOR_KIND = 1;

/**
 * Yields the payload of every data record in a frame-encoded read body. The terminator
 * ends the iteration, throwing the error it carries when the read failed partway. A
 * body that ends without one was cut short in transit.
 */
async function* readRecords(
  stream: ReadableStream<Uint8Array>,
): AsyncGenerator<Uint8Array> {
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  let available = 0;
  let offset = 0;
  let exhausted = false;
  // fill reads until the staged chunks hold size bytes, reporting false when the body
  // ends first.
  const fill = async (size: number): Promise<boolean> => {
    while (available < size && !exhausted) {
      const { value, done } = await reader.read();
      if (done) exhausted = true;
      else {
        chunks.push(value);
        available += value.length;
      }
    }
    return available >= size;
  };
  // take consumes the next size bytes, splicing across chunks only when one does not
  // cover them.
  const take = (size: number): Uint8Array => {
    if (size === 0) return new Uint8Array(0);
    const first = chunks[0];
    if (first.length - offset >= size) {
      const out = first.subarray(offset, offset + size);
      offset += size;
      available -= size;
      if (offset === first.length) {
        chunks.shift();
        offset = 0;
      }
      return out;
    }
    const out = new Uint8Array(size);
    let filled = 0;
    while (filled < size) {
      const chunk = chunks[0];
      const n = Math.min(size - filled, chunk.length - offset);
      out.set(chunk.subarray(offset, offset + n), filled);
      filled += n;
      offset += n;
      available -= n;
      if (offset === chunk.length) {
        chunks.shift();
        offset = 0;
      }
    }
    return out;
  };
  try {
    while (true) {
      if (!(await fill(HEADER_SIZE))) throw new UnexpectedError(TRUNCATED);
      const header = take(HEADER_SIZE);
      const kind = header[0];
      const size = new DataView(
        header.buffer,
        header.byteOffset,
        header.byteLength,
      ).getUint32(1, true);
      if (!(await fill(size))) throw new UnexpectedError(TRUNCATED);
      const payload = take(size);
      if (kind !== TERMINATOR_KIND) {
        yield payload;
        continue;
      }
      if (size === 0) return;
      throw (
        errors.decode(
          errors.payloadZ.parse(JSON.parse(new TextDecoder().decode(payload))),
        ) ?? new UnexpectedError(TRUNCATED)
      );
    }
  } finally {
    reader.releaseLock();
  }
}

const TRUNCATED = "The Core cut the read short before it finished.";

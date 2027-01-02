// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type {
  FileTransport,
  UnaryClient,
  WebSocketClient,
} from "@synnaxlabs/freighter";
import {
  type CrudeSeries,
  type CrudeTimeRange,
  type CrudeTimeStamp,
  errors,
  MultiSeries,
  Size,
  TimeRange,
  TimeSpan,
} from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import { ValidationError } from "@/errors";
import {
  type ChannelRetriever,
  channelsOfWrite,
  type CrudeSamples,
  type ReadUnitOptions,
  type UnitParams,
} from "@/framer/adapter";
import { type Channels, type DeleteOptions, Deleter } from "@/framer/deleter";
import { Feed, type FeedOptions } from "@/framer/feed";
import { Frame } from "@/framer/frame";
import { Iterator, type IteratorConfig } from "@/framer/iterator";
import {
  Reader,
  type ReadFileOptions,
  type ReadOptions,
  type ReadShape,
} from "@/framer/reader";
import { openStreamer, type Streamer, type StreamerConfig } from "@/framer/streamer";
import { timesWithData } from "@/framer/timesWithData";
import {
  type DeletePreview,
  type DiskUsage,
  diskUsageRequestZ,
  diskUsageZ,
} from "@/framer/types.gen";
import { Writer, type WriterConfig, WriterMode } from "@/framer/writer";
import type { project } from "@/project";
import { resource } from "@/resource";

export const resourceID = resource.createIDFactory<string>("framer");
export const TYPE_RESOURCE_ID = resourceID("");

/** Options for a write that opens, commits, and closes its own writer. */
export interface WriteOptions extends channel.ProjectOptions {
  /**
   * When true, the Core stamps the samples when they arrive, so the write holds no
   * time. The start is then where the time range that the write claims begins, so pass
   * the current time.
   */
  arrivalTimed?: boolean;
  /**
   * The unit that the samples are in, such as "psi": see {@link UnitParams}. It wins
   * over the unit of a series. A channel that it does not name takes samples in its own
   * unit, and a write of a series in another unit fails. The unit does not change that
   * of the channel: a read converts the samples.
   */
  unit?: UnitParams;
}

/** Options for a read of the latest samples. */
export interface ReadLatestOptions extends channel.ProjectOptions, ReadUnitOptions {}

/** Options for a measure of the disk space that samples use. */
export interface DiskUsageOptions extends channel.ProjectOptions {
  /**
   * Counts in each time range only what a delete of all the samples of the channels
   * would take, so not the timestamps that other channels also use. Defaults to false.
   */
  deletable?: boolean;
}

/** Options for a write of one channel. */
export interface WriteChannelOptions extends WriteOptions {
  /** The time of each sample. A write of several channels holds "time" in its data. */
  time?: CrudeSeries;
}

// The lookup of a property of a record in a one-shot write. No channel has a key below
// MIN_KEY, so such digits are a path. 0 stays a key that finds no channel: it is the
// key of a channel that was never created.
const propertyLookup = (property: string): channel.Lookup => {
  const lookup = channel.recordLookup(property);
  if (typeof lookup === "string" || lookup === 0 || lookup >= channel.MIN_KEY)
    return lookup;
  return property;
};

/** Config for {@link Client}. */
export interface ClientConfig {
  stream: WebSocketClient;
  unary: UnaryClient;
  file: FileTransport;
  retrieveChannels: ChannelRetriever;
  /**
   * Retrieves the channels of names that are in no group, in the project and the
   * Global tier, or in every project without one. It leaves out a name that finds no
   * channel, or one that the caller cannot retrieve.
   */
  retrieveTopLevel: (
    names: channel.Name[],
    project?: project.Lookup,
  ) => Promise<channel.Payload[]>;
  /** Looks up the key of a project. See {@link project.Client.lookUpKey}. */
  lookUpProject: (lookup: project.Lookup) => Promise<project.Key>;
  /** Receives each failed reconnect attempt of a feed's stream. */
  onRetry?: (error: Error) => void;
  /** The key of the Core node the client connects to, once known. */
  node?: () => number | undefined;
}

/**
 * Reads and writes telemetry on a Core. The `Synnax` client extends it, so do not
 * build one: `read` and `write` cover one-shot access, and the `open*` methods hand
 * back a long-lived stream the caller must close.
 */
export class Client {
  private readonly cfg: ClientConfig;
  private readonly deleter: Deleter;
  private readonly reader: Reader;

  constructor(cfg: ClientConfig) {
    const { unary, file, retrieveChannels } = cfg;
    this.cfg = cfg;
    this.deleter = new Deleter(unary);
    this.reader = new Reader(retrieveChannels, file);
  }

  /**
   * Opens a new iterator over the given channels within the provided time range.
   * @param channels - The channels to iterate over, as channels, keys, or names.
   * @param opts - see {@link IteratorConfig}
   * @returns a new {@link Iterator}.
   */
  async openIterator(
    tr: CrudeTimeRange,
    channels: channel.Params,
    opts?: IteratorConfig,
  ): Promise<Iterator> {
    return await Iterator._open(
      tr,
      channels,
      this.cfg.retrieveChannels,
      this.cfg.stream,
      opts,
    );
  }

  /**
   * Opens a new writer on the given channels.
   * @param config - The configuration for the created writer, see documentation for
   * writerConfig for more detail.
   * @returns a new {@link Writer}.
   */
  async openWriter(config: WriterConfig): Promise<Writer> {
    return await Writer._open(this.cfg.retrieveChannels, this.cfg.stream, config);
  }

  /**
   * Opens a new streamer with the provided configuration.
   * @param config - The channels to stream values from, as a channel, a key, a name,
   * or a list of them, or a full {@link StreamerConfig}.
   */
  async openStreamer(config: StreamerConfig): Promise<Streamer> {
    return await openStreamer(this.cfg.retrieveChannels, this.cfg.stream, config);
  }

  /**
   * Opens a feed over this client. The underlying stream opens on first demand;
   * the caller must close the feed.
   */
  openFeed(options: FeedOptions = {}): Feed {
    return new Feed({
      ...options,
      onRetry: this.cfg.onRetry,
      node: this.cfg.node,
      readRemote: async (tr, keys, reduction) =>
        await this.reader.read(tr, keys, { reduction }),
      retrieveChannels: this.cfg.retrieveChannels,
      openStreamer: async (config) => await this.openStreamer(config),
      readLatest: async (keys, count, tr, contiguous) =>
        await this.readLatestNFrame(keys, count, tr, { contiguous }),
      readEarliest: async (keys, count, tr) =>
        await this.reader.read(tr, keys, { earliest: count }),
    });
  }

  async write(
    start: CrudeTimeStamp,
    channel: channel.Lookup | channel.Payload,
    data: CrudeSamples,
    opts?: WriteChannelOptions,
  ): Promise<void>;

  async write(
    start: CrudeTimeStamp,
    channels: (channel.Lookup | channel.Payload)[],
    data: CrudeSamples[],
    opts?: WriteOptions,
  ): Promise<void>;

  async write(
    start: CrudeTimeStamp,
    data: Record<channel.Key | channel.Name, CrudeSamples>,
    opts?: WriteOptions,
  ): Promise<void>;

  async write(
    start: CrudeTimeStamp,
    channels: channel.Params | Record<channel.Key | channel.Name, CrudeSamples>,
    dataOrOpts?: CrudeSamples | CrudeSamples[] | WriteOptions,
    opts?: WriteChannelOptions,
  ): Promise<void>;

  /**
   * Writes telemetry to the given channels, starting at the given timestamp. It commits
   * and closes before it returns, so the samples land on disk. The data takes the same
   * forms as in {@link Writer.write}. `time` in the data holds the time of the samples,
   * never a channel of that name.
   *
   * @param start - The timestamp of the first sample.
   * @param channels - A channel or a list of channels, with the data after it, or a
   * record of channels to data.
   * @param dataOrOpts - The data of the channels. After a record, the options.
   * @param opts - see {@link WriteChannelOptions}.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {UnauthorizedError} if another writer holds the time of `start` on a
   * channel. Control of a channel at another time does not refuse the write.
   * @throws {ValidationError} if the data type does not match the channel's, or if
   * the `time` option is given for a write of more than one channel, or if `time` in
   * the data is the time of no channel in the write, or if a property of a record
   * reads as a key and is also the name of a top-level channel with another key, or
   * if samples after `start` reach a time that another writer holds.
   * @throws {DiskFullError} if the disk of the Core is full. Write the samples again
   * later.
   */
  async write(
    start: CrudeTimeStamp,
    channels: channel.Params | Record<channel.Key | channel.Name, CrudeSamples>,
    dataOrOpts?: CrudeSamples | CrudeSamples[] | WriteOptions,
    opts?: WriteChannelOptions,
  ): Promise<void> {
    const isRecord = !z.validate(channel.paramsZ, channels);
    const { time, arrivalTimed, project, unit }: WriteChannelOptions =
      (isRecord ? (dataOrOpts as WriteChannelOptions | undefined) : opts) ?? {};
    const data = dataOrOpts as CrudeSamples | CrudeSamples[] | undefined;
    if (time != null && (isRecord || Array.isArray(channels)))
      throw new ValidationError(
        'time is only for a write of one channel. Put "time" in the data.',
      );
    if (isRecord) await this.checkProperties(Object.keys(channels), project);
    const w = await this.openWriter({
      start,
      channels: channelsOfWrite(
        isRecord ? Object.keys(channels).map(propertyLookup) : channels,
      ),
      arrivalTimed,
      project,
      unit,
      mode: WriterMode.Persist,
      errOnUnauthorized: true,
      autoIndexPersistInterval: TimeSpan.MAX,
    });
    try {
      if (isRecord) await w.write(channels);
      else if (time != null) {
        const [lookup] = channel.lookups(channels);
        await w.write({ time, [lookup]: data as CrudeSamples });
      } else await w.write(channels, data);
    } catch (err) {
      // The write error is the cause; a close error would only hide it.
      await w.close().catch(() => {});
      throw errors.fromUnknown(err);
    }
    await w.close();
  }

  // Fails when a property that a one-shot write reads as a key is also the name of
  // another channel, since the data could go to the wrong one.
  private async checkProperties(
    properties: string[],
    project?: project.Lookup,
  ): Promise<void> {
    const digits = properties.filter((p) => {
      const lookup = propertyLookup(p);
      return typeof lookup === "number" && lookup !== 0;
    });
    if (digits.length === 0) return;
    const named = await this.cfg.retrieveTopLevel(digits, project);
    named.forEach(({ name, key }) => {
      if (channel.recordLookup(name) === key) return;
      throw new ValidationError(
        `${name} is the name of channel ${key}, and a record reads it as the key ${name}. Write a list of channels, with the key as a number or the name as a string.`,
      );
    });
  }

  /**
   * Reads every sample in the time range from the given channels.
   *
   * @returns a {@link MultiSeries} for one channel, or a {@link Frame} for a list.
   * @throws {NotFoundError} if a channel does not exist.
   */
  async read(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channel: channel.Lookup | channel.Payload,
    opts?: ReadOptions,
  ): Promise<MultiSeries>;
  async read(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts?: ReadOptions,
  ): Promise<Frame>;
  /**
   * Reads every sample the given channels hold within the time range.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The
   * samples of every range arrive in time order.
   * @param channels - the channels to read, as channels, keys, or names.
   * @param opts - see {@link ReadOptions}.
   * @returns a MultiSeries for one channel, or a Frame for a list, even a list of one.
   */
  async read(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts?: ReadOptions,
  ): Promise<MultiSeries | Frame> {
    const single = !Array.isArray(channels);
    const fr = await this.reader.read(tr, channels, opts, {
      untimed: single,
      contiguous: true,
    });
    // A read of one channel holds only its series, however the lookup keyed them.
    if (single) return new MultiSeries(fr.series);
    return fr;
  }

  /**
   * Reads every sample the given channels hold within the time range as CSV text. The
   * Core writes the CSV, so the caller never holds the whole export in memory.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The CSV
   * has one header, then the rows of every range in time order.
   * @param channels - the channels to read, as channels, keys, or names.
   * @param opts - see {@link ReadFileOptions}.
   * @returns the CSV as a stream of bytes.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not read a channel, or an input of a
   * calculated channel.
   * @throws {ValidationError} if a channel has no clock.
   */
  async readCSV(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts?: ReadFileOptions,
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.reader.readCSV(tr, channels, opts);
  }

  /**
   * Reads every sample the given channels hold within the time range as an NI TDMS
   * file. The Core writes the file, so the caller never holds the whole export in
   * memory.
   *
   * @param tr - the time range to read, or a list of time ranges in any order. The file
   * holds the samples of every range in time order.
   * @param channels - the channels to read, as channels, keys, or names.
   * @param opts - see {@link ReadFileOptions}.
   * @returns the TDMS file as a stream of bytes.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not read a channel, or an input of a
   * calculated channel.
   * @throws {ValidationError} if a channel has no clock.
   */
  async readTDMS(
    tr: CrudeTimeRange | CrudeTimeRange[],
    channels: channel.Params,
    opts?: ReadFileOptions,
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.reader.readTDMS(tr, channels, opts);
  }

  async readLatest(
    channel: channel.Lookup | channel.Payload,
    n: number,
    opts?: ReadLatestOptions,
  ): Promise<MultiSeries>;

  async readLatest(
    channels: channel.Params,
    n: number,
    opts?: ReadLatestOptions,
  ): Promise<Frame>;

  /**
   * Reads the latest n samples from the given channel(s). If fewer than n samples are
   * available, returns only the samples that exist.
   * @param channels - A channel, a key, a name, or a list of them.
   * @param n - The maximum number of samples to read. Defaults to 1.
   * @param opts - see {@link ReadLatestOptions}.
   * @returns A MultiSeries for one channel, or a Frame for a list, even a list of one.
   */
  async readLatest(
    channels: channel.Params,
    n: number = 1,
    opts: ReadLatestOptions = {},
  ): Promise<MultiSeries | Frame> {
    const single = !Array.isArray(channels);
    const shape = { untimed: single, contiguous: true };
    const fr = await this.readLatestNFrame(channels, n, TimeRange.MAX, shape, opts);
    // A read of one channel holds only its series, however the lookup keyed them.
    if (single) return new MultiSeries(fr.series);
    return fr;
  }

  /**
   * Reads when a channel holds stored samples, and none of the samples. A new time
   * range starts where the storage of the channel was interrupted: a new writer opened,
   * a device went offline, or a delete took samples. A pause inside one recording does
   * not start one.
   *
   * @param tr - the time range to look in.
   * @param channel - the channel, by key or by name.
   * @param opts - see {@link channel.ProjectOptions}.
   * @returns the time ranges in time order, cut to tr, with none that overlap or touch.
   * It is empty when the channel stores nothing in tr.
   * @throws {NotFoundError} if the channel does not exist.
   * @throws {AccessDeniedError} if the caller may not read the channel.
   * @throws {ValidationError} if the channel is calculated, since it stores no samples.
   */
  async timesWithData(
    tr: CrudeTimeRange,
    channel: channel.Key | channel.Name,
    { project }: channel.ProjectOptions = {},
  ): Promise<TimeRange[]> {
    const { unary, retrieveChannels } = this.cfg;
    return await timesWithData(unary, retrieveChannels, tr, channel, project);
  }

  private async readLatestNFrame(
    channels: channel.Params,
    n: number,
    tr: TimeRange,
    shape?: ReadShape,
    opts?: ReadLatestOptions,
  ): Promise<Frame> {
    if (n <= 0) return new Frame();
    return await this.reader.read(tr, channels, { ...opts, latest: n }, shape);
  }

  /**
   * Deletes every sample in the time range from the given channels. Deletion is
   * permanent. In a video channel, a delete keeps the frames that the first frame after
   * the time range needs, back to its keyframe.
   * @param opts - see {@link DeleteOptions}.
   */
  async delete(
    channels: channel.Params,
    timeRange: CrudeTimeRange,
    { project, keepRanges = false }: DeleteOptions = {},
  ): Promise<void> {
    const requested = await this.channelsOf(channels, project);
    await this.deleter.delete(requested, timeRange, keepRanges);
  }

  /**
   * @returns what {@link Client.delete} would take with the same arguments: the size of
   * the samples, the disk space that comes back, and the ranges that lose samples. It
   * deletes nothing. The sizes are estimates, because the Core reads no samples for
   * them.
   */
  async previewDelete(
    channels: channel.Params,
    timeRange: CrudeTimeRange,
    { project, keepRanges = false }: DeleteOptions = {},
  ): Promise<DeletePreview> {
    const requested = await this.channelsOf(channels, project);
    return await this.deleter.preview(requested, timeRange, keepRanges);
  }

  /**
   * @returns the disk space that the samples of the given channels use, and their size
   * in each of the time ranges.
   * @param channels - The channels to measure. Defaults to every channel that the user
   * can read. An empty list asks the Core nothing, so the answer holds no disk.
   * @param timeRanges - The time ranges to measure. Defaults to all time.
   * @param opts - see {@link DiskUsageOptions}.
   */
  async diskUsage(
    channels?: channel.Params,
    timeRanges: CrudeTimeRange[] = [],
    { project, deletable = false }: DiskUsageOptions = {},
  ): Promise<DiskUsage> {
    const requested = await this.channelsOf(channels ?? [], project);
    if (channels != null && requested.keys.length === 0 && requested.names.length === 0)
      // The Core reads a request with no channels as one for every channel.
      return {
        channels: [],
        clocks: { size: Size.ZERO, deleted: Size.ZERO },
        timeRanges: timeRanges.map(() => Size.ZERO),
        unread: [],
      };
    return await this.cfg.unary.send(
      "/frame/disk-usage",
      {
        ...requested,
        timeRanges: timeRanges.map((tr) => new TimeRange(tr)),
        deletable,
      },
      diskUsageRequestZ,
      diskUsageZ,
    );
  }

  /** @returns the channels of params, as the Core takes them in a request. */
  private async channelsOf(
    params: channel.Params,
    project?: project.Lookup,
  ): Promise<Channels> {
    const lookups = channel.lookups(params);
    const names = lookups.filter((l): l is channel.Name => typeof l === "string");
    return {
      keys: lookups.filter((l): l is channel.Key => typeof l === "number"),
      names,
      project:
        project == null || names.length === 0
          ? undefined
          : await this.cfg.lookUpProject(project),
    };
  }
}

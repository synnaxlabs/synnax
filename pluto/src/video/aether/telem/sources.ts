// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type framer, query } from "@synnaxlabs/client";
import {
  type destructor,
  type Series,
  TimeStamp,
  type VideoCodec,
} from "@synnaxlabs/x";
import * as z from "zod";

import { telem } from "@/telem/aether";
import { decoder } from "@/video/aether/decoder";
import type { VideoSource, VideoSourceSpec } from "@/video/aether/telem/types";

// With more samples than this in the decoder, the source leaves the rest in the
// subscription, which drops them when a newer keyframe arrives.
const MAX_PENDING = 4;

const streamVideoPropsZ = z.object({
  /** The channel to stream. Zero streams nothing. */
  channel: channel.keyZ,
});

export type StreamVideoProps = z.input<typeof streamVideoPropsZ>;

/** Decodes the live samples of a video channel. */
export class StreamVideo
  extends telem.AbstractSource<typeof streamVideoPropsZ>
  implements VideoSource
{
  static readonly TYPE = "stream-video";
  schema = streamVideoPropsZ;
  unsupported: VideoCodec | undefined = undefined;

  private readonly client: telem.Client | null;
  private readonly onStatusChange: telem.CreateOptions["onStatusChange"];
  // A stream and a decoder fail apart, so one that recovers does not clear the other.
  private readonly streamFailures: telem.FailureReporter;
  private readonly decodeFailures: telem.FailureReporter;
  private open = false;
  private held = false;
  private subscription: framer.Subscription | null = null;
  private unwatch: destructor.Destructor | null = null;
  private decoder: decoder.Decoder<TimeStamp> | null = null;
  private picture: { frame: VideoFrame; time: TimeStamp } | null = null;
  // taken is the snapshot last read. Its samples are never decoded again.
  private taken: framer.Snapshot | null = null;

  constructor(
    client: telem.Client | null,
    props: unknown,
    options?: telem.CreateOptions,
  ) {
    super(props);
    this.client = client;
    this.onStatusChange = options?.onStatusChange;
    this.streamFailures = new telem.FailureReporter(this.onStatusChange);
    this.decodeFailures = new telem.FailureReporter(this.onStatusChange);
  }

  value(): telem.Result<VideoFrame | null> {
    if (this.props.channel === 0) return telem.success(null);
    // A view that opens at recorded video never streams, unless it returns to live.
    if (!this.open && !this.held) this.start();
    const { picture } = this;
    const failure = this.streamFailures.status ?? this.decodeFailures.status;
    return {
      data: picture?.frame ?? null,
      status:
        failure ?? (picture == null ? telem.LOADING_STATUS : telem.SUCCESS_STATUS),
      end: picture?.time,
    };
  }

  setHeld(held: boolean): void {
    if (held === this.held) return;
    this.held = held;
    this.read();
  }

  override cleanup(): void {
    this.stop();
    this.open = false;
    this.unsupported = undefined;
    this.streamFailures.reset();
    this.decodeFailures.reset();
  }

  private start(): void {
    this.open = true;
    const { client } = this;
    if (client == null) {
      this.onStatusChange?.(telem.DISCONNECTED_STATUS);
      return;
    }
    const { channel: key } = this.props;
    this.decoder = new decoder.Decoder({
      lowLatency: true,
      onPicture: (frame, time) => {
        // The decoder can still give pictures of the samples it took before the hold.
        if (this.held) return frame.close();
        this.picture?.frame.close();
        this.picture = { frame, time };
        this.unsupported = undefined;
        this.decodeFailures.reset();
        this.observer.notify();
        this.read();
      },
      onError: (error, unsupported) => {
        this.unsupported = unsupported;
        if (unsupported == null)
          this.decodeFailures.report(error, "Failed to decode video");
        // The view says that the codec does not play in place of the picture, so it
        // posts no status.
        else this.clearPicture();
        this.observer.notify();
      },
    });
    this.subscription = client.feed.subscribe({
      keys: [key],
      limit: { variant: "video" },
    });
    this.subscription.onChange(() => this.read());
    const live = client.channels.watch(key);
    this.unwatch = live.onChange((r) => {
      if (query.Deleted.matches(r)) this.delete();
    });
    if (query.Deleted.matches(live.getCached())) this.delete();
  }

  // Decodes the samples since the last read.
  private read(): void {
    const { subscription, decoder } = this;
    if (this.held || subscription == null || decoder == null) return;
    if (decoder.pending > MAX_PENDING) return;
    const snapshot = subscription.value(this.props.channel);
    if (snapshot === this.taken) return;
    this.taken = snapshot;
    const { status: prev } = this.streamFailures;
    if (this.streamFailures.observe(snapshot.status)) return this.delete();
    if (this.streamFailures.status !== prev) this.observer.notify();
    snapshot.series.series.forEach((series, i) =>
      this.decode(decoder, series, snapshot.time?.series[i]),
    );
  }

  private decode(
    decoder: decoder.Decoder<TimeStamp>,
    series: Series,
    time?: Series,
  ): void {
    let i = 0;
    for (const sample of series as Series<Uint8Array<ArrayBuffer>>) {
      const stamp =
        time == null ? this.client!.now() : new TimeStamp(time.at(i, true) as bigint);
      decoder.decode(sample, stamp);
      i++;
    }
  }

  // Stops the stream of a channel that the Core deleted. The source stays open, so it
  // never subscribes again.
  private delete(): void {
    this.stop();
    this.streamFailures.delete();
    this.observer.notify();
  }

  private stop(): void {
    this.subscription?.close();
    this.subscription = null;
    this.unwatch?.();
    this.unwatch = null;
    this.decoder?.close();
    this.decoder = null;
    this.clearPicture();
    this.taken = null;
  }

  private clearPicture(): void {
    this.picture?.frame.close();
    this.picture = null;
  }
}

/** @returns the spec of a source that decodes the live samples of a video channel. */
export const streamVideo = (props: StreamVideoProps): VideoSourceSpec => ({
  type: StreamVideo.TYPE,
  props,
  variant: "source",
  valueType: "video",
});

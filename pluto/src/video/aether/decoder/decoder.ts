// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  decodeVideoSample,
  errors,
  type VideoCodec,
  type VideoSample,
} from "@synnaxlabs/x";

import { codec } from "@/video/aether/codec";

/** Props for {@link Decoder}. */
export interface Props<T> {
  /**
   * Receives each decoded picture with the tag of its sample. The receiver owns the
   * picture and must close it.
   */
  onPicture: (picture: VideoFrame, tag: T) => void;
  /**
   * Receives each error, and the codec when this machine does not play it. The decoder
   * then waits for the next keyframe.
   */
  onError: (error: Error, unsupported?: VideoCodec) => void;
  /** Called each time that fewer samples wait to decode. */
  onDequeue?: () => void;
  /**
   * Whether each picture comes as soon as its sample decodes, as live video needs.
   * Without it, a decoder can work on several samples at a time, and gives the last of
   * them on a flush.
   */
  lowLatency?: boolean;
}

interface Sent<T> {
  tag: T;
  keyframe: boolean;
}

/**
 * Decodes the samples of one video channel in the order that it gets them, whatever
 * their times. After an error it skips the samples up to the next keyframe.
 */
export class Decoder<T> {
  private readonly props: Props<T>;
  private decoder: VideoDecoder | null = null;
  private config = "";
  // The times that a browser decoder gets must ascend, and those of samples can repeat
  // or go back, so each sample gets a number in place of its time.
  private count = 0;
  // The samples whose pictures are yet to come, by number.
  private readonly sent = new Map<number, Sent<T>>();
  private closed = false;

  constructor(props: Props<T>) {
    this.props = props;
  }

  /** The samples that wait to decode. */
  get pending(): number {
    return this.decoder?.decodeQueueSize ?? 0;
  }

  /**
   * Decodes a sample.
   * @param bytes - The sample of a VIDEO series.
   * @param tag - Comes back with the picture of the sample.
   */
  decode(bytes: Uint8Array, tag: T): void {
    if (this.closed) return;
    try {
      const sample = decodeVideoSample(bytes);
      const { keyframe, data } = sample;
      if (keyframe) this.configure(sample);
      if (this.decoder == null) return;
      this.count++;
      this.sent.set(this.count, { tag, keyframe });
      this.decoder.decode(
        new EncodedVideoChunk({
          type: keyframe ? "key" : "delta",
          timestamp: this.count,
          data,
        }),
      );
    } catch (e) {
      this.release();
      this.props.onError(errors.fromUnknown(e));
    }
  }

  /**
   * Waits until each sample before it gave its picture. The next sample must be a
   * keyframe. An error in a sample goes to onError only.
   */
  async flush(): Promise<void> {
    const { decoder } = this;
    try {
      await decoder?.flush();
    } catch (e) {
      // A decoder that fails or closes also rejects its flush.
      if (decoder != null && decoder.state !== "closed") throw errors.fromUnknown(e);
    }
  }

  /** Releases the WebCodecs decoder. Later samples do nothing. */
  close(): void {
    this.closed = true;
    this.release();
  }

  private release(): void {
    if (this.decoder != null && this.decoder.state !== "closed") this.decoder.close();
    this.decoder = null;
    this.sent.clear();
    this.props.onDequeue?.();
  }

  private receive(picture: VideoFrame): void {
    const { timestamp } = picture;
    const sent = this.sent.get(timestamp);
    if (sent == null) return picture.close();
    this.sent.delete(timestamp);
    // The pictures of the samples before a keyframe come before its own, so the
    // samples that are still there give none.
    if (sent.keyframe)
      for (const earlier of this.sent.keys()) {
        if (earlier > timestamp) break;
        this.sent.delete(earlier);
      }
    this.props.onPicture(picture, sent.tag);
  }

  // With no description in its config, the decoder reads Annex B, and takes a new size
  // from the parameter sets of a keyframe.
  private configure(sample: VideoSample): void {
    const config = codec.stringOf(sample);
    if (config == null)
      throw new Error(
        `a keyframe holds no ${codec.NAMES[sample.codec]} sequence parameter set`,
      );
    if (this.decoder != null && config === this.config) return;
    this.release();
    const decoder = new VideoDecoder({
      output: (picture) => {
        if (decoder === this.decoder) this.receive(picture);
        else picture.close();
      },
      error: (e) => {
        if (decoder !== this.decoder) return;
        this.release();
        // The browser takes back a decoder that is idle or in a hidden page. The next
        // keyframe opens another.
        if (e.name === "QuotaExceededError") return;
        void this.report(e, config, sample.codec);
      },
    });
    decoder.ondequeue = () => this.props.onDequeue?.();
    this.decoder = decoder;
    this.config = config;
    decoder.configure({
      codec: config,
      optimizeForLatency: this.props.lowLatency ?? false,
    });
  }

  // Browsers give different errors for a codec that they do not play, so this asks.
  private async report(error: Error, config: string, used: VideoCodec): Promise<void> {
    let supported: boolean | undefined = true;
    try {
      ({ supported } = await VideoDecoder.isConfigSupported({ codec: config }));
    } catch (e) {
      error = errors.fromUnknown(e);
    }
    if (this.closed) return;
    this.props.onError(error, supported === false ? used : undefined);
  }
}

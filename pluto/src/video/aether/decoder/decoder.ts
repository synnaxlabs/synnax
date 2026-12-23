// Copyright 2026 Synnax Labs, Inc.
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
export interface Props {
  /** Receives each decoded picture. The receiver owns the picture and must close it. */
  onPicture: (picture: VideoFrame) => void;
  /**
   * Receives each error, and the codec when this machine does not play it. The decoder
   * then waits for the next keyframe.
   */
  onError: (error: Error, unsupported?: VideoCodec) => void;
}

/**
 * Decodes the samples of one video channel in order. After an error it skips the
 * samples up to the next keyframe.
 */
export class Decoder {
  private readonly props: Props;
  private decoder: VideoDecoder | null = null;
  private config = "";
  // The latest time of a sample, and the time of the last picture. The second is later
  // when samples have equal times.
  private latest = 0;
  private timestamp = 0;
  private closed = false;

  constructor(props: Props) {
    this.props = props;
  }

  /** The samples that wait to decode. */
  get pending(): number {
    return this.decoder?.decodeQueueSize ?? 0;
  }

  /**
   * Decodes a sample.
   * @param bytes - The sample of a VIDEO series.
   * @param timestamp - The time of the sample in microseconds. The picture carries it,
   * or the next whole number when it does not ascend. A keyframe can set the time back.
   */
  decode(bytes: Uint8Array, timestamp: number): void {
    if (this.closed) return;
    try {
      const sample = decodeVideoSample(bytes);
      if (sample.keyframe) {
        // The times that one browser decoder gets must ascend, so an earlier one opens
        // another.
        if (timestamp < this.latest) {
          this.release();
          this.latest = timestamp;
          this.timestamp = timestamp - 1;
        }
        this.configure(sample);
      }
      if (this.decoder == null) return;
      this.latest = Math.max(timestamp, this.latest);
      this.timestamp = Math.max(timestamp, this.timestamp + 1);
      this.decoder.decode(
        new EncodedVideoChunk({
          type: sample.keyframe ? "key" : "delta",
          timestamp: this.timestamp,
          data: sample.data,
        }),
      );
    } catch (e) {
      this.release();
      this.props.onError(errors.fromUnknown(e));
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
        if (decoder === this.decoder) this.props.onPicture(picture);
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
    this.decoder = decoder;
    this.config = config;
    decoder.configure({ codec: config, optimizeForLatency: true });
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

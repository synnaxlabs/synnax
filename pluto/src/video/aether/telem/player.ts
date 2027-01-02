// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type framer } from "@synnaxlabs/client";
import {
  type destructor,
  errors,
  type Series,
  sleep,
  staticWindow,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type VideoCodec,
} from "@synnaxlabs/x";
import * as z from "zod";

import { telem } from "@/telem/aether";
import { decoder } from "@/video/aether/decoder";
import { Recorded } from "@/video/aether/telem/recorded";
import type { VideoPlayer, VideoPlayerSpec } from "@/video/aether/telem/types";

// The pictures that wait for their time while the video plays. A decoder holds a
// picture until the player closes it, and has few of them.
const AHEAD = 12;
const LOOK_AHEAD = TimeSpan.seconds(2);
// A drag that rests this long shows the exact picture.
const REST = TimeSpan.milliseconds(60);
// A recording whose newest sample is younger than this still goes on.
const TAIL = TimeSpan.seconds(5);
const TAIL_PERIOD = TimeSpan.milliseconds(200);

const playVideoPropsZ = z.object({
  /** The channel to play. Zero plays nothing. */
  channel: channel.keyZ,
  /** The time to open at, paused. Absent opens at live. */
  start: TimeStamp.z.optional(),
});

export type PlayVideoProps = z.input<typeof playVideoPropsZ>;

interface Sample {
  bytes: Uint8Array<ArrayBuffer>;
  time: TimeStamp;
  /** Whether a break in the recording comes before the sample. */
  first: boolean;
}

interface Target {
  time: TimeStamp;
  /** False for the keyframe before the time, which decodes at once. */
  exact: boolean;
}

interface Picture {
  frame: VideoFrame;
  sample: Sample;
}

interface Run {
  /** The position at the clock time since, in milliseconds. */
  from: TimeStamp;
  since: number;
  /** The pictures that wait for their time. */
  queue: Picture[];
  room: sync.Notifier;
  /** Whether a picture showed since the start. */
  shown: boolean;
  /**
   * What follows the pictures of the queue: more of them, those that the camera records
   * now, or none.
   */
  next: "more" | "tail" | "end";
  /**
   * Whether the decoder gave all of its pictures at the tail. Null until the queue runs
   * out there.
   */
  drain: { done: boolean } | null;
}

const drop = ({ frame }: Picture): void => frame.close();

const samplesOf = ({ series, time }: framer.Snapshot): Sample[] => {
  const out: Sample[] = [];
  let next: bigint | null = null;
  series.series.forEach((s, i) => {
    let j = 0;
    for (const bytes of s as Series<Uint8Array<ArrayBuffer>>) {
      out.push({
        bytes,
        time: new TimeStamp(time!.series[i].at(j, true) as bigint),
        first: j === 0 && next != null && s.alignment !== next,
      });
      j++;
    }
    next = s.alignmentBounds.upper;
  });
  return out;
};

/** Plays the recorded samples of a video channel: seeks, drags, steps, and plays. */
export class PlayVideo
  extends telem.AbstractSource<typeof playVideoPropsZ>
  implements VideoPlayer
{
  static readonly TYPE = "play-video";
  schema = playVideoPropsZ;
  unsupported: VideoCodec | undefined = undefined;
  position: TimeStamp | null = null;
  playing = false;
  speed = 1;

  private readonly client: telem.Client | null;
  private readonly recordedFailures: telem.FailureReporter;
  private readonly readFailures: telem.FailureReporter;
  private readonly decodeFailures: telem.FailureReporter;
  private readonly stored: Recorded;
  private open = false;
  private held = false;
  private stopHistoryChanges: destructor.Destructor | null = null;
  private subscription: framer.Subscription | null = null;
  // changed wakes the reads that wait for the subscription.
  private readonly changed = new sync.Notifier();
  private rest: sync.Notifier | null = null;
  private decoder: decoder.Decoder<Sample> | null = null;
  private onPicture: (picture: Picture) => void = drop;
  // landed is true once a seek gave the picture of its time, or found none.
  private landed = false;
  private picture: Picture | null = null;
  private target: Target | null = null;
  // A drag stops the clock until its release.
  private dragging = false;
  private steps = 0;
  private busy = false;
  private run: Run | null = null;

  constructor(
    client: telem.Client | null,
    props: unknown,
    options?: telem.CreateOptions,
  ) {
    super(props);
    this.client = client;
    this.recordedFailures = new telem.FailureReporter(options?.onStatusChange);
    this.readFailures = new telem.FailureReporter(options?.onStatusChange);
    this.decodeFailures = new telem.FailureReporter(options?.onStatusChange);
    this.stored = new Recorded({
      read: async (tr) => await client!.timesWithData(tr, this.props.channel),
      onChange: () => this.observer.notify(),
      onResult: (e) => {
        if (e == null) this.recordedFailures.reset();
        else this.recordedFailures.report(e, "Failed to find recorded video");
      },
    });
    this.rewind();
  }

  get recorded(): TimeRange[] {
    return this.stored.ranges;
  }

  get seeking(): boolean {
    return this.busy || this.waiting;
  }

  value(): telem.Result<VideoFrame | null> {
    this.start();
    const { picture, landed } = this;
    const failure = this.readFailures.status ?? this.decodeFailures.status;
    return {
      data: picture?.frame ?? null,
      status: failure ?? (landed ? telem.SUCCESS_STATUS : telem.LOADING_STATUS),
      end: picture?.sample.time,
    };
  }

  pauseAt(time: TimeStamp): void {
    this.live();
    this.position = time;
    this.observer.notify();
  }

  seek(time: TimeStamp, dragging: boolean = false): void {
    if (this.position == null) this.playing = true;
    this.halt();
    this.steps = 0;
    this.position = time;
    this.dragging = dragging;
    this.target = { time, exact: !dragging };
    this.wake();
    this.observer.notify();
    void this.work();
  }

  step(count: number): void {
    if (this.position == null) return;
    this.halt();
    this.playing = false;
    this.dragging = false;
    this.steps += count;
    this.wake();
    this.observer.notify();
    void this.work();
  }

  play(): void {
    if (this.position == null || this.playing) return;
    // The recorded time ranges can load after the picture. With neither, a pause only
    // held the live picture.
    if (this.recorded.length === 0 && this.picture == null && !this.seeking)
      return this.live();
    this.playing = true;
    this.observer.notify();
    this.roll();
  }

  pause(): void {
    if (this.position == null || !this.playing) return;
    this.halt();
    this.playing = false;
    // A paused view stands at its picture, unless a seek still looks for one.
    if (this.picture != null && !this.busy) this.position = this.picture.sample.time;
    this.observer.notify();
  }

  setSpeed(speed: number): void {
    if (speed === this.speed) return;
    this.speed = speed;
    if (this.run != null && this.position != null) this.anchor(this.run, this.position);
    this.observer.notify();
  }

  live(): void {
    this.halt();
    this.release();
    this.target = null;
    this.dragging = false;
    this.steps = 0;
    this.position = null;
    this.playing = false;
    this.speed = 1;
    this.landed = false;
    this.unsupported = undefined;
    this.show(null);
    this.subscription?.close();
    this.subscription = null;
    this.wake();
    this.readFailures.reset();
    this.decodeFailures.reset();
    this.observer.notify();
  }

  setHeld(held: boolean): void {
    if (held === this.held) return;
    this.held = held;
    if (this.open) this.stored.setOpen(!held);
    if (held) this.halt();
    else if (this.waiting) void this.work();
    else this.roll();
  }

  override cleanup(): void {
    this.live();
    this.stopHistoryChanges?.();
    this.stopHistoryChanges = null;
    this.stored.setOpen(false);
    this.recordedFailures.reset();
    this.open = false;
    this.rewind();
  }

  // Stands at the time that the player opens at. The first read looks for its picture.
  private rewind(): void {
    const { start } = this.props;
    if (start == null) return;
    this.position = start;
    this.target = { time: start, exact: true };
  }

  private start(): void {
    if (this.open || this.client == null || this.props.channel === 0) return;
    this.open = true;
    this.stopHistoryChanges = this.client.feed.onHistoryChange(this.props.channel, () =>
      this.stored.invalidate(),
    );
    this.stored.setOpen(!this.held);
    if (this.waiting && !this.held) void this.work();
  }

  // Whether a seek or a step waits for the one in work.
  private get waiting(): boolean {
    return this.target != null || this.steps !== 0;
  }

  // Ends the rest of a drag, and the wait for a read that fails.
  private wake(): void {
    this.rest?.notify();
    this.changed.notify();
  }

  // Lets the seek in work land, then takes only the newest target. So a drag shows
  // pictures even when they come slower than the pointer moves. The steps that wait
  // become one move, so a held key stops when it is released.
  private async work(): Promise<void> {
    if (this.busy || !this.open) return;
    this.busy = true;
    while (this.open && this.waiting)
      try {
        const { target, steps } = this;
        if (target == null) {
          this.steps = 0;
          await this.move(steps);
          continue;
        }
        this.target = null;
        await this.find(target);
        if (this.target != null || target.exact) continue;
        this.rest = new sync.Notifier();
        await this.rest.wait(REST);
        this.rest = null;
        if (this.position?.equals(target.time) === true && this.target == null)
          this.target = { time: target.time, exact: true };
      } catch (e) {
        this.decodeFailures.report(errors.fromUnknown(e), "Failed to play video");
        this.observer.notify();
      }
    this.busy = false;
    this.observer.notify();
    this.roll();
  }

  // Shows the last picture at or before the time of the target.
  private async find({ time, exact }: Target): Promise<void> {
    const samples = await this.read(time, time, () => this.position != null);
    if (samples == null) return;
    await this.decodeLast(exact ? samples : samples.slice(0, 1));
  }

  // Moves by the count of pictures from the one that shows. One read can hold fewer of
  // them, and the rest wait for the next move.
  private async move(count: number): Promise<void> {
    const current = (): boolean => this.position != null;
    const from = await this.standing(current);
    if (from == null) return;
    let samples: Sample[] | null;
    let moved: number;
    if (count < 0) {
      const before = from.sub(TimeSpan.NANOSECOND);
      samples = await this.read(before, before, current);
      if (samples == null) return;
      moved = -Math.min(-count, samples.length);
      samples = samples.slice(0, samples.length + moved + 1);
    } else {
      const next = await this.following(from, current);
      if (next == null || next.length === 0) return;
      moved = Math.min(count, next.length);
      const { time } = next[moved - 1];
      samples = await this.read(time, time, current);
    }
    if (samples == null || samples.length === 0) return;
    this.steps += count - moved;
    await this.decodeLast(samples);
    if (this.position != null && this.target == null && this.picture != null) {
      this.position = this.picture.sample.time;
      this.observer.notify();
    }
  }

  // Returns the time of the picture that shows. After a pause of live, the player has
  // no picture, and its position can be between two, so a read gives the time.
  private async standing(current: () => boolean): Promise<TimeStamp | null> {
    const { picture, position } = this;
    if (picture != null || position == null) return picture?.sample.time ?? null;
    const samples = await this.read(position, position, current);
    return samples && (samples.at(-1)?.time ?? position);
  }

  // Shows the picture of the last sample. The first one must be a keyframe.
  private async decodeLast(samples: Sample[]): Promise<void> {
    const last = samples.at(-1);
    if (last != null && this.picture?.sample.time.equals(last.time) === true) return;
    let newest: Picture | null = null;
    this.onPicture = (p) => {
      newest?.frame.close();
      newest = p;
    };
    samples.forEach((s) => this.decode(s));
    const { decoder } = this;
    await decoder?.flush();
    const picture = newest as Picture | null;
    // A return to live released the decoder.
    if (this.decoder !== decoder || this.position == null)
      return picture?.frame.close();
    this.onPicture = drop;
    this.landed = true;
    this.show(picture);
  }

  private show(picture: Picture | null): void {
    if (this.picture === picture) return;
    this.picture?.frame.close();
    this.picture = picture;
    this.observer.notify();
  }

  private decode(sample: Sample): void {
    this.decoder ??= new decoder.Decoder({
      onPicture: (frame, sample) => {
        this.unsupported = undefined;
        this.decodeFailures.reset();
        this.onPicture({ frame, sample });
      },
      onError: (error, unsupported) => {
        this.unsupported = unsupported;
        if (unsupported == null)
          this.decodeFailures.report(error, "Failed to decode video");
        this.observer.notify();
      },
      onDequeue: () => this.run?.room.notify(),
    });
    this.decoder.decode(sample.bytes, sample);
  }

  // Reads the samples from the keyframe of the last picture at or before start, up to
  // end. Returns null once it is no longer current.
  private async read(
    start: TimeStamp,
    end: TimeStamp,
    current: () => boolean,
  ): Promise<Sample[] | null> {
    const { channel: key } = this.props;
    const request: framer.VideoRequest = {
      keys: [key],
      window: staticWindow(new TimeRange(start, end)),
      limit: { variant: "video" },
    };
    // Another read can own the subscription by now.
    if (!current()) return null;
    if (this.subscription == null) {
      this.subscription = this.client!.feed.subscribe(request);
      this.subscription.onChange(() => this.changed.notify());
    } else this.subscription.update(request);
    while (current() && this.subscription != null) {
      const snapshot = this.subscription.value(key);
      const { status: prev } = this.readFailures;
      this.readFailures.observe(snapshot.status);
      if (this.readFailures.status !== prev) this.observer.notify();
      if (snapshot.status.variant === "success") return samplesOf(snapshot);
      // A read that fails goes on until it lands, or until the view moves on.
      if (snapshot.status.variant === "error" && this.waiting) return null;
      await this.changed.wait(null);
    }
    return null;
  }

  // Returns the next samples after the time, over any break in the recording. Returns
  // none at its end, and null once it is no longer current.
  private async following(
    time: TimeStamp,
    current: () => boolean,
  ): Promise<Sample[] | null> {
    let start = time;
    let span = LOOK_AHEAD.mult(Math.max(this.speed, 1));
    while (true) {
      const end = start.add(span);
      // A window that ends now is new each time, so it reads what the camera recorded
      // since the last one.
      const now = TimeStamp.max(this.client!.now(), start);
      const samples = await this.read(start, TimeStamp.min(end, now), current);
      if (samples == null) return null;
      const next = samples.filter((s) => s.time.after(time));
      if (next.length > 0) {
        // The read after a break does not hold the samples before it.
        if (start !== time) next[0].first = true;
        return next;
      }
      const part = this.stored.endingAfter(end);
      if (part == null) return [];
      if (part.start.after(end)) {
        start = part.start;
        span = LOOK_AHEAD;
      } else span = span.mult(2);
    }
  }

  // Starts the clock at the position, unless something holds it.
  private roll(): void {
    const { position: from } = this;
    if (from == null || !this.playing || this.dragging) return;
    if (this.held || this.busy || this.run != null) return;
    this.run = {
      from,
      since: performance.now(),
      queue: [],
      room: new sync.Notifier(),
      shown: false,
      next: "more",
      drain: null,
    };
    void this.feed(this.run, from);
    this.advance(this.run);
  }

  // Stops the clock, and drops the pictures that wait for it.
  private halt(): void {
    const { run } = this;
    if (run == null) return;
    this.run = null;
    run.queue.forEach(({ frame }) => frame.close());
    run.room.notify();
    this.changed.notify();
    this.release();
  }

  // Closes the decoder. The next sample opens a new one.
  private release(): void {
    this.onPicture = drop;
    this.decoder?.close();
    this.decoder = null;
  }

  private anchor(run: Run, at: TimeStamp): void {
    run.from = at;
    run.since = performance.now();
  }

  // Keeps the queue of the run full.
  private async feed(run: Run, from: TimeStamp): Promise<void> {
    const current = (): boolean => this.run === run;
    // The samples up to the picture that shows only bring the decoder to it.
    let newest = this.picture?.sample.time ?? from;
    this.onPicture = (p) => {
      if (!p.sample.time.after(newest)) return p.frame.close();
      newest = p.sample.time;
      run.queue.push(p);
    };
    try {
      const end = TimeStamp.min(
        from.add(LOOK_AHEAD),
        TimeStamp.max(this.client!.now(), from),
      );
      let samples = await this.read(from, end, current);
      let last = newest;
      while (samples != null) {
        run.next = "more";
        if (run.drain != null) {
          run.drain = null;
          // After a flush, a decoder goes on only from a keyframe.
          samples = await this.read(last, samples.at(-1)!.time, current);
          if (samples == null) return;
        }
        for (const sample of samples) {
          while (current() && this.pending(run) >= AHEAD) await run.room.wait(null);
          // The decoder can hold the last pictures before a break.
          if (sample.first) await this.decoder?.flush();
          if (!current()) return;
          this.decode(sample);
          last = sample.time;
        }
        samples = await this.following(last, current);
        while (samples?.length === 0) {
          if (last.span(this.client!.now()).greaterThan(TAIL)) {
            await this.decoder?.flush();
            run.next = "end";
            return;
          }
          run.next = "tail";
          await sleep.sleep(TAIL_PERIOD);
          samples = await this.following(last, current);
        }
      }
    } catch (e) {
      this.fail(run, e);
    }
  }

  // Makes the decoder give the pictures that it still works on, or holds until the next
  // sample.
  private async drain(run: Run): Promise<void> {
    const drain = { done: false };
    run.drain = drain;
    try {
      await this.decoder?.flush();
      drain.done = true;
    } catch (e) {
      this.fail(run, e);
    }
  }

  private fail(run: Run, e: unknown): void {
    if (this.run !== run) return;
    this.decodeFailures.report(errors.fromUnknown(e), "Failed to play video");
    this.pause();
  }

  private pending(run: Run): number {
    return run.queue.length + (this.decoder?.pending ?? 0);
  }

  // Shows the picture of the clock's time.
  private advance(run: Run): void {
    if (this.run !== run || this.position == null) return;
    const elapsed = TimeSpan.milliseconds((performance.now() - run.since) * this.speed);
    let at = run.from.add(elapsed);
    const [next] = run.queue;
    if (next == null) {
      if (run.next === "tail") {
        if (run.drain?.done === true) return this.live();
        // A slow decoder can have pictures still to give. A flush makes it decode again
        // from a keyframe, so the flush waits until no sample is in line.
        if (run.drain == null && this.pending(run) === 0) void this.drain(run);
      }
      // Play from the end goes on to live.
      if (run.next === "end") return run.shown ? this.pause() : this.live();
      // The clock waits for the decoder.
      at = this.position;
      this.anchor(run, at);
    } else if (next.sample.first && next.sample.time.after(at)) {
      at = next.sample.time;
      this.anchor(run, at);
    }
    let due: Picture | null = null;
    while (run.queue.length > 0 && !run.queue[0].sample.time.after(at)) {
      due?.frame.close();
      due = run.queue.shift()!;
    }
    const moved = !at.equals(this.position);
    this.position = at;
    if (due != null) {
      run.shown = true;
      this.landed = true;
      this.show(due);
      run.room.notify();
    } else if (moved) this.observer.notify();
    requestAnimationFrame(() => this.advance(run));
  }
}

/** @returns the spec of a source that plays the recorded samples of a video channel. */
export const playVideo = (props: PlayVideoProps): VideoPlayerSpec => ({
  type: PlayVideo.TYPE,
  props,
  variant: "source",
  valueType: "video-player",
});

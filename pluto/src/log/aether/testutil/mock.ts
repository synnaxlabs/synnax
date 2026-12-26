// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, status } from "@synnaxlabs/client";
import {
  deep,
  type destructor,
  observe,
  type TimeRange,
  type TimeStamp,
} from "@synnaxlabs/x";

import {
  type Filter,
  type LogEntry,
  type LogSource,
  type LogSourceSpec,
  ZERO_FILTER,
} from "@/log/aether/telem/types";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

export class MockSource implements LogSource {
  static readonly TYPE = telemTest.TEST_SOURCE_TYPE;
  status: status.Status = telem.SUCCESS_STATUS;
  private _entries: LogEntry[] = [];
  private activeChannels: Set<channel.Key> = new Set();
  private readonly observable = new observe.Observer<void>();

  value(): telem.Result<LogEntry[]> {
    const { activeChannels, status } = this;
    if (activeChannels.size === 0) return { data: this._entries, status };
    const data = this._entries.filter((e) => activeChannels.has(e.channelKey));
    return { data, status };
  }

  /** The last filter the log set. */
  filter: Filter = ZERO_FILTER;

  /** Notifies a change of filter, as a source that reloads its entries does. */
  setFilter(filter: Filter): void {
    if (deep.equal(this.filter, filter)) return;
    this.filter = filter;
    this.notify();
  }

  /** The number of times the log asked for older entries. */
  loadOlderCalls = 0;

  loadOlder(): void {
    this.loadOlderCalls++;
  }

  /** The number of times the log asked for newer entries. */
  loadNewerCalls = 0;

  loadNewer(): void {
    this.loadNewerCalls++;
  }

  live = true;

  timeRange: TimeRange | null = null;

  exhausted = false;

  /** Whether samples streamed in since the log last asked. */
  streamedIn = false;

  arrived(): boolean {
    const { streamedIn } = this;
    this.streamedIn = false;
    return streamedIn;
  }

  /** The number of times the log asked to return to the newest samples. */
  resumeCalls = 0;

  resume(): void {
    this.resumeCalls++;
  }

  reached: TimeStamp | null = null;

  stalled = false;

  setChannels(channels: channel.Key[]): void {
    this.activeChannels = new Set(channels);
  }

  onChange(handler: observe.Handler<void>): destructor.Destructor {
    return this.observable.onChange(handler);
  }

  push(...entries: LogEntry[]): void {
    this._entries.push(...entries);
  }

  setEntries(entries: LogEntry[]): void {
    this._entries = entries;
  }

  notify(): void {
    this.observable.notify();
  }

  cleanup(): void {
    this._entries = [];
    this.activeChannels.clear();
  }
}

export const registerMockSource = (
  testId: string,
  source: MockSource,
): destructor.Destructor => telemTest.registerInstance(testId, source);

export const mockSourceSpec = (testId: string): LogSourceSpec => ({
  type: telemTest.TEST_SOURCE_TYPE,
  props: { testId },
  variant: "source",
  valueType: "log",
});

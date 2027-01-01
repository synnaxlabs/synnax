// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useState } from "react";

import type { command } from "@/vis/command/aether";
import { useSent, type UseSentProps } from "@/vis/command/useSent";

/** Draft is the state of a field that edits a value and sends it to a target. */
export interface Draft<V> {
  /** value is the value the field shows, or null when none is known. */
  value: V | null;
  /**
   * dirty is true while an edit waits to be sent, or the field shows a value the target
   * does not report.
   */
  dirty: boolean;
  /**
   * staged is true while an edit waits to be sent, also an edit that repeats the value
   * the field showed without it. A new report drops a repeat, or an edit it matches.
   */
  staged: boolean;
  /** typing is true while a person types text that is not a value yet. */
  typing: boolean;
  /**
   * asked is what the target was asked for last. Null while an edit waits, and while
   * nobody knows it.
   */
  asked: command.Asked<V> | null;
  /**
   * sent is what the field sent last, for the field to wait on. Unlike asked, it never
   * holds what another control sent.
   */
  sent: command.Sent<V>;
  /** setTyping marks the start and the end of typed text that is not a value yet. */
  setTyping: (typing: boolean) => void;
  /**
   * edit stages a value for the field to show. Null discards the edit.
   */
  edit: (value: V | null) => void;
  /**
   * send marks the shown value as sent. The field keeps showing it until the target
   * reports a new value, so a write that fails stays visible and dirty.
   */
  send: () => void;
}

interface Edited<V> {
  value: V;
  /** The value the field showed without the edit, when the edit was made. */
  base: V | null;
}

interface Pending<V> {
  value: V;
  target: V | null;
}

const TARGET = "target";

const NONE: channel.Key[] = [];

const noop = (): void => {};

/**
 * @returns the draft of a field in a preview, which takes no edit.
 * @param dirty - Whether the field shows its Set button.
 */
export const previewDraft = <V>(value: V | null, dirty: boolean = false): Draft<V> => ({
  value,
  dirty,
  staged: false,
  typing: false,
  asked: null,
  sent: { value: null, sends: 0, waits: false },
  setTyping: noop,
  edit: noop,
  send: noop,
});

/** UseDraftOptions tell when the field waits no more for what it sent. */
export interface UseDraftOptions extends Partial<
  Pick<UseSentProps<unknown>, "lost" | "channels">
> {}

/**
 * useDraft tracks a field that edits and sends a value to a target, such as a command
 * channel. Without an edit or a pending send, the field follows the target.
 *
 * @param target - is the value the target reports, or null when none is known.
 */
export const useDraft = <V>(
  target: V | null,
  { lost = false, channels = NONE }: UseDraftOptions = {},
): Draft<V> => {
  const [edited, setEdited] = useState<Edited<V> | null>(null);
  const [pending, setPending] = useState<Pending<V> | null>(null);
  const [typing, setTyping] = useState(false);
  const { sent, record } = useSent<V>({
    reported: { [TARGET]: target },
    lost,
    channels,
  });
  // Any new report settles a send, since the target can hold a value other than the
  // one sent, such as a rounded number. A set during render, behind a guard, makes
  // React retry before it commits.
  const settled =
    pending != null && (target !== pending.target || target === pending.value);
  if (settled) setPending(null);
  const base = (settled ? null : pending?.value) ?? target;
  // A new base drops an edit that repeats the old one, or that the new one matches, so
  // the field keeps following the target.
  const dropped =
    edited != null &&
    base !== edited.base &&
    (edited.value === edited.base || edited.value === base);
  if (dropped) setEdited(null);
  const staged = edited != null && !dropped;
  const value = staged ? edited.value : base;
  const waits = staged || typing;
  return {
    value,
    dirty: waits || value !== target,
    staged,
    typing,
    asked: waits || value == null ? null : { value, sends: sent.sends },
    sent,
    setTyping,
    edit: (next) => {
      setTyping(false);
      setEdited(next == null ? null : { value: next, base });
    },
    send: () => {
      if (value != null) {
        setPending({ value, target });
        record(TARGET, value);
      }
      setEdited(null);
    },
  };
};

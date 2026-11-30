// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, icd } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import { useRef } from "react";

import type { Field } from "@/platform/icd/read";
import { Task } from "@/platform/task";

export interface UseSuitParams<V, F extends Field> {
  /** The form path of the value to keep suited. */
  path: deep.Target<V>;
  /** The message whose format the value must suit. */
  message: icd.Message | null;
  /** @returns the fields that value must suit, or null when it suits none. */
  fieldsOf: (message: icd.Message) => F[] | null;
  /** @returns value, changed to suit fields, which fieldsOf gives of message. */
  suit: (value: V, fields: F[], message: icd.Message) => V;
  /** @returns the channels that value binds. */
  bound: (value: V) => channel.Key[];
  /** @returns value, with each channel that its field does not take unbound. */
  unbind: (value: V, fields: F[], channels: channel.Channel[]) => V;
}

interface Sent<V> {
  message: icd.Message;
  /** The last value that a correction set. */
  value: V;
  /** The values that corrections replaced since the last edit by the user. */
  replaced: V[];
}

/**
 * Keeps the value at path suited to a message, whose edits can leave a value that the
 * Core refuses to save. It suits the value at once, then unbinds once the bound
 * channels are retrieved. A failed retrieval skips only the unbinding. A correction
 * that the Core refuses waits for the next change of the message or the value.
 */
export const useSuit = <V, F extends Field>({
  path,
  message,
  fieldsOf,
  suit,
  bound,
  unbind,
}: UseSuitParams<V, F>) => {
  const client = PSynnax.use();
  const { get, set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const handleError = Status.useAsyncErrorHandler();
  const value = PForm.useFieldValue(path);
  const sent = useRef<Sent<V> | null>(null);
  useAsyncEffect(
    async (signal) => {
      const fields = message == null ? null : fieldsOf(message);
      if (isPreview || message == null || fields == null) return;
      const last = sent.current?.message === message ? sent.current : null;
      const current = get(path).value;
      // The form puts back a value that a correction replaced when it undoes a refused
      // save.
      if (last?.replaced.some((v) => deep.equal(v, current))) return;
      const replaced =
        last != null && deep.equal(last.value, current) ? [...last.replaced] : [];
      const correct = (next: V) => {
        const held = get(path).value;
        if (deep.equal(next, held)) return;
        replaced.push(held);
        sent.current = { message, value: next, replaced };
        set(path, next);
      };
      correct(suit(get(path).value, fields, message));
      if (client == null) return;
      await handleError(async () => {
        const channels = await client.channels.retrieve(bound(get(path).value));
        if (!signal.aborted) correct(unbind(get(path).value, fields, channels));
      }, "Failed to retrieve the channels of a message");
    },
    [isPreview, client, message, value],
  );
};

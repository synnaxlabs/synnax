// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";

import { Task } from "@/platform/task";

type Bindings = icd.ReadMessage | icd.WriteMessage;
type ChannelBinding = icd.ReadBinding | icd.ChannelWriteBinding;

const hasChannel = (b: icd.ReadBinding | icd.WriteBinding): b is ChannelBinding =>
  "channel" in b;

type InheritFolders = <M extends Bindings>(
  prior: M,
  next: M,
  selected?: icd.FieldKey,
) => M;

/**
 * @returns a function that gives next, an edit of prior. Each field that had no channel
 * in prior, on or off, gets its channel in the folder of the selected field's channel,
 * or else in that of the last one that is on in prior.
 */
export const useInheritFolders = (): InheritFolders => {
  const inheritFolder = Task.useInheritFolder();
  return (prior, next, selected) => {
    const on = prior.bindings.filter(hasChannel);
    const held = [...on, ...prior.disabledBindings.filter(hasChannel)];
    const copied = held.find(({ field }) => field === selected) ?? on.at(-1);
    const keys = new Set(held.map(({ field }) => field));
    return {
      ...next,
      bindings: next.bindings.map((b) =>
        hasChannel(b) && !keys.has(b.field) ? inheritFolder(b, copied) : b,
      ),
    };
  };
};

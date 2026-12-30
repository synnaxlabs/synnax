// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type PropsWithChildren, type ReactElement, useState } from "react";

import { context } from "@/context";

/** What a copy event wrote. */
export interface Copied {
  mime: string;
  payload: string;
  text?: string;
}

/** The last copy of each kind of content, by its MIME type. */
export interface Copies {
  get: (mime: string) => Copied | undefined;
  /** @returns the newest copy of any kind that wrote the text. */
  find: (text: string) => Copied | undefined;
  add: (copied: Copied) => void;
}

export const createCopies = (): Copies => {
  const copies = new Map<string, Copied>();
  return {
    get: (mime) => copies.get(mime),
    find: (text) => [...copies.values()].reverse().find((c) => c.text === text),
    add: (copied) => {
      // A map keeps the place of a key that it holds, so the newest goes in again.
      copies.delete(copied.mime);
      copies.set(copied.mime, copied);
    },
  };
};

const [Context, useCopies] = context.create<Copies | null>({
  defaultValue: null,
  displayName: "Clipboard.Context",
});
export { useCopies };

/**
 * Shares the last copy between the elements in it, so a menu can paste into one what
 * another copied. Without it, each element pastes only its own last copy.
 */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const [copies] = useState(createCopies);
  return <Context value={copies}>{children}</Context>;
};

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, TimeSpan } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import type { Cell } from "@/table/cells";
import type { CopySources } from "@/table/queries";
import type { UseSurfaceReturn } from "@/table/surface";

// A copy writes at once, inside its event, so it cannot wait for the worker.
const PERIOD = TimeSpan.milliseconds(500);

type CellTexts = Record<string, string | null>;

interface Texts {
  publish: Cell.PublishText;
  /** Takes the texts that the worker sent for the cells. */
  receive: (cells: string[], texts: CellTexts) => void;
  /** Drops the texts of all but the cells, because no one keeps them up to date. */
  keep: (cells: string[]) => void;
  /** Takes the texts of values that cells share, by the key of the value. */
  receiveReads: (texts: CellTexts) => void;
  /** Drops the texts of all but the values, because no one keeps them up to date. */
  keepReads: (keys: string[]) => void;
  /** @returns the text that a cell shows, or null while it is not known. */
  textOf: (cellKey: string) => string | null;
  /** @returns the text of a value that cells share, or null while it is not known. */
  textOfRead: (key: string) => string | null;
}

const createTexts = (): Texts => {
  const shown = new Map<string, string | null>();
  let read = new Map<string, string | null>();
  let drawn = new Map<string, string | null>();
  return {
    publish: (cellKey, text): destructor.Destructor => {
      shown.set(cellKey, text);
      return () => shown.delete(cellKey);
    },
    receive: (cells, texts) => {
      // The worker leaves out a cell with no value.
      drawn = new Map(
        cells.map((key) => [key, texts[key] === undefined ? "" : texts[key]]),
      );
    },
    keep: (cells) => {
      const kept = new Set(cells);
      drawn = new Map([...drawn].filter(([key]) => kept.has(key)));
    },
    receiveReads: (texts) =>
      Object.entries(texts).forEach(([key, text]) => read.set(key, text)),
    keepReads: (keys) => {
      const kept = new Set(keys);
      read = new Map([...read].filter(([key]) => kept.has(key)));
    },
    textOf: (cellKey) => (shown.has(cellKey) ? shown : drawn).get(cellKey) ?? null,
    textOfRead: (key) => read.get(key) ?? null,
  };
};

/**
 * Asks at once and then every {@link PERIOD} while the page shows, one request at a
 * time, until a call to the function that it returns.
 */
export const poll = (
  request: () => Promise<CellTexts>,
  receive: (texts: CellTexts) => void,
): destructor.Destructor => {
  let isPending = false;
  let isOver = false;
  const ask = async (): Promise<void> => {
    if (isPending || document.hidden) return;
    isPending = true;
    try {
      const texts = await request();
      if (!isOver) receive(texts);
    } catch (err) {
      console.error("failed to read the values of the selected cells", err);
    }
    isPending = false;
  };
  void ask();
  const timer = setInterval(() => void ask(), PERIOD.milliseconds);
  return () => {
    isOver = true;
    clearInterval(timer);
  };
};

export interface UseTextsProps extends CopySources {
  /** Whether the table is on screen, where a person can copy them. */
  visible: boolean;
  request: UseSurfaceReturn["requestTexts"];
}

export type UseTextsReturn = Pick<Texts, "publish" | "textOf" | "receiveReads">;

/**
 * Keeps the text that each cell shows ready for a copy. No value goes through React, so
 * a sample renders nothing.
 */
export const useTexts = ({
  drawn,
  reads,
  visible,
  request,
}: UseTextsProps): UseTextsReturn => {
  const [texts] = useState(createTexts);
  const { publish, receive, keep, receiveReads, keepReads } = texts;
  useEffect(() => {
    keep(visible ? drawn : []);
    if (!visible || drawn.length === 0) return;
    return poll(
      async () => await request(drawn),
      (texts) => receive(drawn, texts),
    );
  }, [drawn, visible, request, receive, keep]);
  useEffect(
    () => keepReads(visible ? reads.map(({ key }) => key) : []),
    [reads, visible, keepReads],
  );
  const readOf = new Map(
    reads.flatMap(({ key, cells }) => cells.map((cell) => [cell, key])),
  );
  const textOf = (cellKey: string): string | null => {
    const read = readOf.get(cellKey);
    return read == null ? texts.textOf(cellKey) : texts.textOfRead(read);
  };
  return { publish, textOf, receiveReads };
};

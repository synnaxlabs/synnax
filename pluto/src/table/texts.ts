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
import type { UseSurfaceReturn } from "@/table/surface";

// A copy writes at once, inside its event, so it cannot wait for the worker.
const PERIOD = TimeSpan.milliseconds(500);

interface Texts {
  publish: Cell.PublishText;
  /** Takes the texts that the worker sent for the cells. */
  receive: (cells: string[], texts: Record<string, string | null>) => void;
  /** Drops the texts of all but the cells, because no one keeps them up to date. */
  keep: (cells: string[]) => void;
  /** @returns the text that a cell shows, or null while it is not known. */
  textOf: (cellKey: string) => string | null;
}

const createTexts = (): Texts => {
  const shown = new Map<string, string | null>();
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
    textOf: (cellKey) => (shown.has(cellKey) ? shown : drawn).get(cellKey) ?? null,
  };
};

export interface UseTextsProps {
  /** The cells that a copy can take. */
  cells: string[];
  /** Whether the table is on screen, where a person can copy them. */
  visible: boolean;
  request: UseSurfaceReturn["requestTexts"];
}

export type UseTextsReturn = Pick<Texts, "publish" | "textOf">;

/**
 * Keeps the text that each cell shows ready for a copy. No value goes through React, so
 * a sample renders nothing.
 */
export const useTexts = ({
  cells,
  visible,
  request,
}: UseTextsProps): UseTextsReturn => {
  const [{ publish, receive, keep, textOf }] = useState(createTexts);
  useEffect(() => {
    keep(visible ? cells : []);
    if (!visible || cells.length === 0) return;
    let isPending = false;
    let isOver = false;
    const ask = async (): Promise<void> => {
      if (isPending || document.hidden) return;
      isPending = true;
      try {
        const texts = await request(cells);
        if (!isOver) receive(cells, texts);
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
  }, [cells, visible, request, receive, keep]);
  return { publish, textOf };
};

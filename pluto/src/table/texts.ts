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
  /** Takes the texts that the worker sent. */
  receive: (drawn: Record<string, string>) => void;
  textOf: (cellKey: string) => string;
}

const createTexts = (): Texts => {
  const shown = new Map<string, string>();
  let drawn: Record<string, string> = {};
  return {
    publish: (cellKey, text): destructor.Destructor => {
      shown.set(cellKey, text);
      return () => shown.delete(cellKey);
    },
    receive: (next) => {
      drawn = next;
    },
    textOf: (cellKey) => shown.get(cellKey) ?? drawn[cellKey] ?? "",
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
  const [{ publish, receive, textOf }] = useState(createTexts);
  useEffect(() => {
    if (!visible || cells.length === 0) return;
    let isPending = false;
    let isOver = false;
    const ask = async (): Promise<void> => {
      if (isPending || document.hidden) return;
      isPending = true;
      try {
        const texts = await request(cells);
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
  }, [cells, visible, request, receive]);
  return { publish, textOf };
};

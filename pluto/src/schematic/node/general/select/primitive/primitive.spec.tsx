// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { type ReactElement, useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Primitive } from "@/schematic/node/general/select/primitive";
import { Command } from "@/vis/command";

const OPTIONS = [{ key: "a", name: "A", value: 7 }];

interface StagedProps {
  onSend: (value: number) => void;
  onClickDelay?: number;
}

/** A select with a pick that waits for Set. */
const Staged = (props: StagedProps): ReactElement => {
  const draft = Command.useDraft<string>(null);
  useEffect(() => draft.edit("a"), []);
  return <Primitive.Select {...props} draft={draft} options={OPTIONS} />;
};

describe("select symbol", () => {
  describe("activation delay", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    const renderSelect = (onSend: (v: number) => void, delay?: number) =>
      render(<Staged onSend={onSend} onClickDelay={delay} />);

    it("should show no Set button without an edit", () => {
      const { queryByText } = render(
        <Primitive.Select
          draft={Command.previewDraft("a")}
          options={OPTIONS}
          onSend={vi.fn()}
        />,
      );
      expect(queryByText("Set")).toBeNull();
    });

    it("should send on a plain click without a delay", () => {
      const onSend = vi.fn();
      const { getByText } = renderSelect(onSend);
      fireEvent.click(getByText("Set"));
      expect(onSend).toHaveBeenCalledWith(7);
    });

    it("should swallow a click shorter than the delay", () => {
      const onSend = vi.fn();
      const { getByText } = renderSelect(
        onSend,
        TimeSpan.milliseconds(500).nanoseconds,
      );
      const btn = getByText("Set");
      fireEvent.mouseDown(btn);
      fireEvent.mouseUp(document);
      fireEvent.click(btn);
      vi.advanceTimersByTime(1000);
      expect(onSend).not.toHaveBeenCalled();
    });

    it("should send after the delay while the button stays held", () => {
      const onSend = vi.fn();
      const { getByText } = renderSelect(
        onSend,
        TimeSpan.milliseconds(500).nanoseconds,
      );
      fireEvent.mouseDown(getByText("Set"));
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(onSend).toHaveBeenCalledWith(7);
    });
  });
});

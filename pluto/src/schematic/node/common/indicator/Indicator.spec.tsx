// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { act, cleanup, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Indicator } from "@/schematic/node/common/indicator";

describe("Indicator", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  describe("useMissing", () => {
    interface SymbolProps {
      silent?: channel.Key[];
    }

    const Symbol = ({ silent = [1] }: SymbolProps): string =>
      Indicator.useMissing(silent).join() || "fine";

    interface SheetProps extends SymbolProps {
      visible?: boolean;
    }

    // A hidden schematic draws no symbols.
    const Sheet = ({ visible = true, ...rest }: SheetProps): ReactElement => (
      <Indicator.Provider visible={visible}>
        {visible && <Symbol {...rest} />}
      </Indicator.Provider>
    );

    const wait = (ms: number): void =>
      act(() => {
        vi.advanceTimersByTime(ms);
      });

    it("should give the first sample a second to arrive", () => {
      const { container } = render(<Sheet />);
      wait(900);
      expect(container.textContent).toBe("fine");
      wait(200);
      expect(container.textContent).toBe("1");
    });

    it("should give it a second again when the schematic shows again", () => {
      const { container, rerender } = render(<Sheet />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<Sheet visible={false} />);
      wait(5000);
      rerender(<Sheet />);
      expect(container.textContent).toBe("fine");
      wait(900);
      expect(container.textContent).toBe("fine");
      wait(200);
      expect(container.textContent).toBe("1");
    });

    it("should miss nothing of a symbol whose channels all sent", () => {
      const { container } = render(<Sheet silent={[]} />);
      wait(1100);
      expect(container.textContent).toBe("fine");
    });

    it("should leave out a symbol with no channel", () => {
      const { container } = render(<Sheet silent={[0, 2]} />);
      wait(1100);
      expect(container.textContent).toBe("2");
    });
  });
});

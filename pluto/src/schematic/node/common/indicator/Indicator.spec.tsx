// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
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

    it("should give a symbol that comes later a second of its own", () => {
      const Late = ({ added }: { added: boolean }): ReactElement => (
        <Indicator.Provider visible>
          <Symbol silent={[]} />
          {added && <Symbol />}
        </Indicator.Provider>
      );
      const { container, rerender } = render(<Late added={false} />);
      wait(5000);
      rerender(<Late added />);
      expect(container.textContent).toBe("finefine");
      wait(900);
      expect(container.textContent).toBe("finefine");
      wait(200);
      expect(container.textContent).toBe("fine1");
    });

    it("should give a new channel of a symbol a second of its own", () => {
      const { container, rerender } = render(<Sheet />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<Sheet silent={[1, 2]} />);
      expect(container.textContent).toBe("1");
      wait(900);
      expect(container.textContent).toBe("1");
      wait(200);
      expect(container.textContent).toBe("1,2");
      // One that sends leaves the other as it was.
      rerender(<Sheet silent={[2]} />);
      expect(container.textContent).toBe("2");
    });

    it("should give a channel a second again after it sent", () => {
      const { container, rerender } = render(<Sheet />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<Sheet silent={[]} />);
      rerender(<Sheet />);
      expect(container.textContent).toBe("fine");
      wait(1100);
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

  describe("useReports", () => {
    interface SheetProps {
      visible: boolean;
      silent?: Record<string, channel.Key[]>;
    }

    const Symbol = ({
      name,
      silent,
    }: {
      name: string;
      silent: channel.Key[];
    }): null => {
      const missing = Indicator.useMissing(silent);
      const report = useMemoDeepEqual<Indicator.Report>({
        name,
        stale: [],
        missing,
        unmatched: [],
        unreadable: [],
        deleted: false,
      });
      Indicator.useReport(name, Indicator.isShown(report) ? report : null);
      return null;
    };

    const renderReports = (initial: SheetProps) => {
      const seen: string[] = [];
      const Reader = (): null => {
        const names = [...Indicator.useReports().keys()].sort().join();
        if (seen.at(-1) !== names) seen.push(names);
        return null;
      };
      const Sheet = ({ visible, silent = {} }: SheetProps): ReactElement => (
        <Indicator.Provider visible={visible}>
          <Reader />
          {visible &&
            Object.entries(silent).map(([name, channels]) => (
              <Symbol key={name} name={name} silent={channels} />
            ))}
        </Indicator.Provider>
      );
      const { rerender } = render(<Sheet {...initial} />);
      return {
        seen,
        show: (props: SheetProps): void => rerender(<Sheet {...props} />),
      };
    };

    // React draws at the end of each act, so the clock goes in small steps.
    const wait = async (ms: number): Promise<void> => {
      for (let passed = 0; passed < ms; passed += 50)
        await act(async () => {
          await vi.advanceTimersByTimeAsync(50);
        });
    };

    it("should keep its answer while the schematic hides and shows again", async () => {
      const silent = { a: [1], b: [2] };
      const { seen, show } = renderReports({ visible: true, silent });
      await wait(2000);
      expect(seen).toEqual(["", "a,b"]);
      show({ visible: false, silent });
      await wait(5000);
      show({ visible: true, silent });
      await wait(5000);
      expect(seen).toEqual(["", "a,b"]);
    });

    it("should keep its answer when the symbols draw late", async () => {
      const silent = { a: [1] };
      const { seen, show } = renderReports({ visible: true, silent });
      await wait(2000);
      show({ visible: false });
      await wait(5000);
      show({ visible: true });
      await wait(900);
      show({ visible: true, silent });
      await wait(5000);
      expect(seen).toEqual(["", "a"]);
    });

    it("should drop a symbol whose channel sent while the schematic was hidden", async () => {
      const { seen, show } = renderReports({
        visible: true,
        silent: { a: [1], b: [2] },
      });
      await wait(2000);
      show({ visible: false });
      await wait(5000);
      show({ visible: true, silent: { a: [], b: [2] } });
      await wait(2000);
      expect(seen).toEqual(["", "a,b", "b"]);
    });
  });
});

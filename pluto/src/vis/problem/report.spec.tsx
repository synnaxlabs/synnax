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

import { Problem } from "@/vis/problem";

const FINE: Problem.Report = {
  name: "",
  stale: [],
  missing: [],
  unmatched: [],
  unreadable: [],
  deleted: [],
};

describe("reports of parts", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  describe("useMissing", () => {
    interface PartProps {
      silent?: channel.Key[];
    }

    const Part = ({ silent = [1] }: PartProps): string =>
      Problem.useMissing(silent).join() || "fine";

    interface ViewProps extends PartProps {
      visible?: boolean;
    }

    // A hidden view can draw no parts.
    const View = ({ visible = true, ...rest }: ViewProps): ReactElement => (
      <Problem.Provider visible={visible} editable={false}>
        {visible && <Part {...rest} />}
      </Problem.Provider>
    );

    const wait = (ms: number): void =>
      act(() => {
        vi.advanceTimersByTime(ms);
      });

    it("should give the first sample a second to arrive", () => {
      const { container } = render(<View />);
      wait(900);
      expect(container.textContent).toBe("fine");
      wait(200);
      expect(container.textContent).toBe("1");
    });

    it("should give it a second again when the view shows again", () => {
      const { container, rerender } = render(<View />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<View visible={false} />);
      wait(5000);
      rerender(<View />);
      expect(container.textContent).toBe("fine");
      wait(900);
      expect(container.textContent).toBe("fine");
      wait(200);
      expect(container.textContent).toBe("1");
    });

    it("should give a part that comes later a second of its own", () => {
      const Late = ({ added }: { added: boolean }): ReactElement => (
        <Problem.Provider visible editable={false}>
          {added && <Part />}
        </Problem.Provider>
      );
      const { container, rerender } = render(<Late added={false} />);
      wait(5000);
      rerender(<Late added />);
      expect(container.textContent).toBe("fine");
      wait(900);
      expect(container.textContent).toBe("fine");
      wait(200);
      expect(container.textContent).toBe("1");
    });

    it("should give a new channel of a part a second of its own", () => {
      const { container, rerender } = render(<View />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<View silent={[1, 2]} />);
      expect(container.textContent).toBe("1");
      wait(900);
      expect(container.textContent).toBe("1");
      wait(200);
      expect(container.textContent).toBe("1,2");
      // One that sends leaves the other as it was.
      rerender(<View silent={[2]} />);
      expect(container.textContent).toBe("2");
    });

    it("should give a channel a second again after it sent", () => {
      const { container, rerender } = render(<View />);
      wait(1100);
      expect(container.textContent).toBe("1");
      rerender(<View silent={[]} />);
      rerender(<View />);
      expect(container.textContent).toBe("fine");
      wait(1100);
      expect(container.textContent).toBe("1");
    });

    it("should miss nothing of a part whose channels all sent", () => {
      const { container } = render(<View silent={[]} />);
      wait(1100);
      expect(container.textContent).toBe("fine");
    });

    it("should leave out a part with no channel", () => {
      const { container } = render(<View silent={[0, 2]} />);
      wait(1100);
      expect(container.textContent).toBe("2");
    });
  });

  describe("useReport", () => {
    const setup = () => {
      const reported: (Problem.Report | null)[] = [];
      const returned = new Set<Problem.Report>();
      const Reader = (): null => {
        reported.push(Problem.useReported("a"));
        return null;
      };
      // The reader keeps its identity, so only a new report draws it again.
      const reader = <Reader />;
      const Part = (report: Partial<Problem.Report>): null => {
        returned.add(Problem.useReport("a", { ...FINE, ...report }));
        return null;
      };
      const view = (report: Partial<Problem.Report>): ReactElement => (
        <Problem.Provider visible editable={false}>
          {reader}
          <Part {...report} />
        </Problem.Provider>
      );
      const { rerender } = render(view({}));
      return {
        reported,
        returned,
        /** Draws the part with the report, and lets the readers hear of it. */
        draw: (report: Partial<Problem.Report>): void => {
          rerender(view(report));
          act(() => {
            vi.advanceTimersByTime(50);
          });
        },
      };
    };

    it.each<[string, Partial<Problem.Report>]>([
      ["stopped", { stale: [1] }],
      ["never sent", { missing: [1] }],
      ["names no entry", { unmatched: [1] }],
      ["could not load", { unreadable: [1] }],
      ["is deleted", { deleted: [1] }],
      ["is not set", { unset: true }],
    ])("should hold a part whose channel %s, until it is fine", (_, wrong) => {
      const { reported, draw } = setup();
      draw(wrong);
      expect(reported).toEqual([null, { ...FINE, ...wrong }]);
      draw({});
      expect(reported).toEqual([null, { ...FINE, ...wrong }, null]);
    });

    it("should count a deleted channel as deleted alone", () => {
      const { reported, draw } = setup();
      draw({
        stale: [1, 2],
        missing: [1],
        unmatched: [1],
        unreadable: [1, 3],
        deleted: [1],
      });
      expect(reported.at(-1)).toEqual({
        ...FINE,
        stale: [2],
        unreadable: [3],
        deleted: [1],
      });
    });

    it("should wake no reader while the part draws again with one problem", () => {
      const { reported, returned, draw } = setup();
      draw({ stale: [1] });
      draw({ stale: [1] });
      draw({ stale: [1] });
      expect(reported).toHaveLength(2);
      expect(returned.size).toBe(2);
      draw({ stale: [1, 2] });
      expect(reported).toHaveLength(3);
    });
  });

  describe("useReports", () => {
    interface ViewProps {
      visible: boolean;
      silent?: Record<string, channel.Key[]>;
    }

    const Part = ({ name, silent }: { name: string; silent: channel.Key[] }): null => {
      Problem.useReport(name, { ...FINE, name, missing: Problem.useMissing(silent) });
      return null;
    };

    const renderReports = (initial: ViewProps) => {
      const seen: string[] = [];
      const Reader = (): null => {
        const names = [...Problem.useReports().keys()].sort().join();
        if (seen.at(-1) !== names) seen.push(names);
        return null;
      };
      const View = ({ visible, silent = {} }: ViewProps): ReactElement => (
        <Problem.Provider visible={visible} editable={false}>
          <Reader />
          {visible &&
            Object.entries(silent).map(([name, channels]) => (
              <Part key={name} name={name} silent={channels} />
            ))}
        </Problem.Provider>
      );
      const { rerender } = render(<View {...initial} />);
      return {
        seen,
        show: (props: ViewProps): void => rerender(<View {...props} />),
      };
    };

    // React draws at the end of each act, so the clock goes in small steps.
    const wait = async (ms: number): Promise<void> => {
      for (let passed = 0; passed < ms; passed += 50)
        await act(async () => {
          await vi.advanceTimersByTimeAsync(50);
        });
    };

    it("should keep its answer while the view hides and shows again", async () => {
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

    it("should keep its answer when the parts draw late", async () => {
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

    it("should drop a part whose channel sent while the view was hidden", async () => {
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

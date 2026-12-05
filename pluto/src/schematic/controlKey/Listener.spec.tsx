// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { ControlKey } from "@/schematic/controlKey";

interface Spy {
  down: Mock<() => void>;
  up: Mock<() => void>;
  click: Mock<() => void>;
}

const spy = (): Spy => ({ down: vi.fn(), up: vi.fn(), click: vi.fn() });

const calls = ({ down, up, click }: Spy): number[] =>
  [down, up, click].map((f) => f.mock.calls.length);

const KEYS = [
  schematic.controlKeyZ.parse({ function: 1, node: "valve" }),
  schematic.controlKeyZ.parse({
    function: 5,
    shifted: true,
    node: "tank",
    interaction: "open",
  }),
  schematic.controlKeyZ.parse({ function: 7, node: "deleted" }),
];

const DELAY = TimeSpan.milliseconds(500);

interface NodeProps {
  nodeKey: string;
  targets: ControlKey.Targets;
}

const Node = ({ nodeKey, targets }: NodeProps): null => {
  ControlKey.useTargets(nodeKey, targets);
  return null;
};

interface HarnessProps {
  targets: Record<string, ControlKey.Targets>;
  acquired?: boolean;
  keysActive?: () => boolean;
  onAdd?: (status: Status.Status) => void;
}

const Harness = ({
  targets,
  acquired = true,
  keysActive = () => true,
  onAdd,
}: HarnessProps): ReactElement => (
  <Status.Aggregator onAdd={onAdd}>
    <Shortcut.Provider os="Windows">
      <Shortcut.Area active keysActive={keysActive}>
        <ControlKey.Provider>
          {Object.entries(targets).map(([key, t]) => (
            <Node key={key} nodeKey={key} targets={t} />
          ))}
          <ControlKey.Listener
            schematic="main"
            name="Main"
            keys={KEYS}
            acquired={acquired}
          />
        </ControlKey.Provider>
      </Shortcut.Area>
    </Shortcut.Provider>
  </Status.Aggregator>
);

const F1 = { key: "F1", code: "F1" };
const SHIFT_F5 = { key: "F5", code: "F5", shiftKey: true };

const press = (init: KeyboardEventInit): boolean => fireEvent.keyDown(window, init);
const lift = (init: KeyboardEventInit): boolean => fireEvent.keyUp(window, init);

describe("ControlKey.Listener", () => {
  let valve: Spy;
  let part: Spy;
  let targets: Record<string, ControlKey.Targets>;

  beforeEach(() => {
    valve = spy();
    part = spy();
    targets = {
      valve: { whole: valve },
      tank: { parts: { open: part } },
      deleted: {},
    };
  });

  describe("while the schematic holds control", () => {
    it("should run down at the key down, then up and click at the key up", () => {
      render(<Harness targets={targets} />);
      press(F1);
      expect(calls(valve)).toEqual([1, 0, 0]);
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 1]);
    });

    it("should press the part interaction that a shifted key names", () => {
      render(<Harness targets={targets} />);
      press(SHIFT_F5);
      lift(SHIFT_F5);
      expect(calls(part)).toEqual([1, 1, 1]);
      expect(calls(valve)).toEqual([0, 0, 0]);
    });

    it("should not press the shifted key's control for the key alone", () => {
      render(<Harness targets={targets} />);
      press({ key: "F5", code: "F5" });
      lift({ key: "F5", code: "F5" });
      expect(calls(part)).toEqual([0, 0, 0]);
    });

    it("should end a press when Shift comes up before the function key", () => {
      render(<Harness targets={targets} />);
      press(SHIFT_F5);
      lift({ key: "Shift", code: "ShiftLeft" });
      expect(calls(part)).toEqual([1, 0, 0]);
      lift({ key: "F5", code: "F5" });
      expect(calls(part)).toEqual([1, 1, 1]);
    });

    it("should ignore the auto-repeat of a held key", () => {
      render(<Harness targets={targets} />);
      press(F1);
      press({ ...F1, repeat: true });
      press({ ...F1, repeat: true });
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 1]);
    });

    it("should keep the first press of a key that goes down again with no key up", () => {
      render(<Harness targets={targets} />);
      press(F1);
      press(F1);
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 1]);
    });

    it("should ignore a key typed into a text field", () => {
      const { getByRole } = render(
        <>
          <input aria-label="Name" />
          <Harness targets={targets} />
        </>,
      );
      const input = getByRole("textbox");
      expect(fireEvent.keyDown(input, F1)).toBe(true);
      fireEvent.keyUp(input, F1);
      expect(calls(valve)).toEqual([0, 0, 0]);
    });

    it("should ignore a key that another handler prevented", () => {
      render(<Harness targets={targets} />);
      const e = new KeyboardEvent("keydown", { ...F1, cancelable: true });
      e.preventDefault();
      act(() => {
        window.dispatchEvent(e);
      });
      lift(F1);
      expect(calls(valve)).toEqual([0, 0, 0]);
    });

    it.each([["ctrlKey"], ["metaKey"], ["altKey"]])(
      "should ignore a key pressed with %s",
      (mod) => {
        render(<Harness targets={targets} />);
        expect(press({ ...F1, [mod]: true })).toBe(true);
        lift(F1);
        expect(calls(valve)).toEqual([0, 0, 0]);
      },
    );

    it("should prevent the default action of a bound key only", () => {
      render(<Harness targets={targets} />);
      expect(press(F1)).toBe(false);
      expect(press({ key: "F3", code: "F3" })).toBe(true);
      expect(press({ key: "a", code: "KeyA" })).toBe(true);
    });

    it("should prevent the default action of a key whose node has no target", () => {
      render(<Harness targets={targets} />);
      expect(press({ key: "F7", code: "F7" })).toBe(false);
      lift({ key: "F7", code: "F7" });
      expect(calls(valve)).toEqual([0, 0, 0]);
    });

    it("should run up once and no click when the window loses the focus", () => {
      render(<Harness targets={targets} />);
      press(F1);
      fireEvent.blur(window);
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 0]);
    });

    it("should end a held press with up and no click when control ends", () => {
      const { rerender } = render(<Harness targets={targets} />);
      press(F1);
      rerender(<Harness targets={targets} acquired={false} />);
      expect(calls(valve)).toEqual([1, 1, 0]);
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 0]);
    });

    it("should end a held press with up and no click at unmount", () => {
      const { unmount } = render(<Harness targets={targets} />);
      press(F1);
      unmount();
      expect(calls(valve)).toEqual([1, 1, 0]);
    });

    it("should run the newest targets of a node", () => {
      const next = spy();
      const { rerender } = render(<Harness targets={targets} />);
      rerender(<Harness targets={{ ...targets, valve: { whole: next } }} />);
      press(F1);
      lift(F1);
      expect(calls(valve)).toEqual([0, 0, 0]);
      expect(calls(next)).toEqual([1, 1, 1]);
    });

    it("should not render other nodes when the targets of a node change", () => {
      let renders = 0;
      const Counted = (): null => {
        renders++;
        ControlKey.useTargets("other", {});
        return null;
      };
      let bump!: () => void;
      const Changing = (): null => {
        const [count, setCount] = useState(0);
        bump = () => setCount((c) => c + 1);
        ControlKey.useTargets("valve", { whole: { click: () => count } });
        return null;
      };
      render(
        <ControlKey.Provider>
          <Counted />
          <Changing />
        </ControlKey.Provider>,
      );
      const before = renders;
      act(() => bump());
      expect(renders).toBe(before);
    });
  });

  describe("while the area of the schematic takes no keys", () => {
    it("should ignore the key and let its default action run", () => {
      render(<Harness targets={targets} keysActive={() => false} />);
      expect(press(F1)).toBe(true);
      lift(F1);
      expect(calls(valve)).toEqual([0, 0, 0]);
    });

    it("should run up and no click at a key up after the area stopped taking keys", () => {
      let active = true;
      render(<Harness targets={targets} keysActive={() => active} />);
      press(F1);
      active = false;
      lift(F1);
      expect(calls(valve)).toEqual([1, 1, 0]);
    });
  });

  describe("while the schematic does not hold control", () => {
    it("should add a warning status and press nothing", () => {
      const onAdd = vi.fn<(status: Status.Status) => void>();
      render(<Harness targets={targets} acquired={false} onAdd={onAdd} />);
      expect(press(SHIFT_F5)).toBe(false);
      lift(SHIFT_F5);
      expect(calls(part)).toEqual([0, 0, 0]);
      expect(onAdd).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          key: "control-key-main",
          variant: "warning",
          name: "Main",
          message: "Control key not active",
          description: "Take control of Main to use Shift+F5.",
        }),
      );
    });

    it("should add no status for the auto-repeat of a held key", () => {
      const onAdd = vi.fn<(status: Status.Status) => void>();
      render(<Harness targets={targets} acquired={false} onAdd={onAdd} />);
      press(F1);
      press({ ...F1, repeat: true });
      expect(onAdd).toHaveBeenCalledOnce();
    });

    it("should add no status for a key that no control key binds", () => {
      const onAdd = vi.fn<(status: Status.Status) => void>();
      render(<Harness targets={targets} acquired={false} onAdd={onAdd} />);
      press({ key: "F2", code: "F2" });
      expect(onAdd).not.toHaveBeenCalled();
    });

    it("should not press for a key that went down before control began", () => {
      const { rerender } = render(<Harness targets={targets} acquired={false} />);
      press(F1);
      rerender(<Harness targets={targets} />);
      press({ ...F1, repeat: true });
      lift(F1);
      expect(calls(valve)).toEqual([0, 0, 0]);
    });
  });

  describe("with a hold delay", () => {
    beforeEach(() => {
      vi.useFakeTimers();
      valve = spy();
      targets = { valve: { whole: { click: valve.click, delay: DELAY } } };
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    const hold = (ms: number): void => {
      act(() => {
        vi.advanceTimersByTime(ms);
      });
    };

    it("should click once the key has stayed down for the delay", () => {
      render(<Harness targets={targets} />);
      press(F1);
      hold(DELAY.milliseconds - 1);
      expect(valve.click).not.toHaveBeenCalled();
      hold(1);
      expect(valve.click).toHaveBeenCalledOnce();
      lift(F1);
      expect(valve.click).toHaveBeenCalledOnce();
    });

    it("should not click for a key up before the delay", () => {
      render(<Harness targets={targets} />);
      press(F1);
      hold(DELAY.milliseconds - 1);
      lift(F1);
      hold(DELAY.milliseconds);
      expect(valve.click).not.toHaveBeenCalled();
    });

    it("should not click when control ended during the hold", () => {
      const { rerender } = render(<Harness targets={targets} />);
      press(F1);
      rerender(<Harness targets={targets} acquired={false} />);
      hold(DELAY.milliseconds);
      expect(valve.click).not.toHaveBeenCalled();
    });

    it("should not click when the area stopped taking keys during the hold", () => {
      let active = true;
      render(<Harness targets={targets} keysActive={() => active} />);
      press(F1);
      active = false;
      hold(DELAY.milliseconds);
      expect(valve.click).not.toHaveBeenCalled();
    });

    it("should not click when the window lost the focus during the hold", () => {
      render(<Harness targets={targets} />);
      press(F1);
      fireEvent.blur(window);
      hold(DELAY.milliseconds);
      expect(valve.click).not.toHaveBeenCalled();
    });
  });
});

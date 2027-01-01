// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Dialog } from "@/dialog";
import { createResizeObserver } from "@/hooks";
import { Input } from "@/input";
import { List } from "@/list";
import { Modal } from "@/modal";
import { renderThemed } from "@/styletest";
import { Tabs } from "@/tabs";
import { Tooltip } from "@/tooltip";

const SHOWN = "Main valve";

const KEYS = Array.from({ length: 50 }, (_, i) => `key-${i}`);

const InModal = ({ children }: PropsWithChildren): ReactElement => (
  <Dialog.Frame variant="modal" visible>
    <Modal.Frame>
      <Modal.Body>
        <p>{SHOWN}</p>
        {children}
      </Modal.Body>
    </Modal.Frame>
  </Dialog.Frame>
);

// A loop needs an element that is no deeper in the page than the box.
const DEPTH = 20;

const Deep = ({
  levels,
  children,
}: PropsWithChildren<{ levels: number }>): ReactNode =>
  levels === 0 ? (
    children
  ) : (
    <div>
      <Deep levels={levels - 1}>{children}</Deep>
    </div>
  );

interface WidthStore {
  get: () => number;
  set: (width: number) => void;
  subscribe: (listener: () => void) => () => void;
}

const createWidthStore = (): WidthStore => {
  let width = 0;
  const listeners = new Set<() => void>();
  return {
    get: () => width,
    set: (next) => {
      width = next;
      for (const listener of listeners) listener();
    },
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
};

/**
 * A page that keeps the width of a box in a store, as a plot does. Its button resizes
 * the box and mounts the children in one frame, so the report of the box renders them.
 */
const Page = ({ children }: PropsWithChildren): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [store] = useState(createWidthStore);
  const width = useSyncExternalStore(store.subscribe, store.get);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el == null) return;
    const observer = new ResizeObserver(() => store.set(el.offsetWidth));
    observer.observe(el);
    return () => observer.disconnect();
  }, [store]);
  const handleClick = (): void => {
    requestAnimationFrame(() => {
      if (ref.current != null) ref.current.style.width = "80px";
      setOpen(true);
    });
  };
  return (
    <>
      <button onClick={handleClick}>Open</button>
      <Deep levels={DEPTH}>
        <div
          ref={ref}
          data-testid="box"
          data-width={width}
          style={{ width: 50, height: 10 }}
        />
      </Deep>
      {open && children}
    </>
  );
};

const nothing = (): void => {};

/** @returns the ResizeObserver loop errors that the window reports. */
const watchLoops = (): string[] => {
  const loops: string[] = [];
  const handleError = ({ message }: ErrorEvent): void => {
    if (message.startsWith("ResizeObserver loop")) loops.push(message);
  };
  window.addEventListener("error", handleError);
  onTestFinished(() => window.removeEventListener("error", handleError));
  return loops;
};

describe("createResizeObserver", () => {
  it.each([
    ["a modal", <InModal key="modal" />],
    [
      "a virtual list in a modal",
      <InModal key="list">
        <List.Frame data={KEYS} virtual>
          <p>Above the list</p>
          <List.Scroll style={{ height: 200 }}>
            <List.Items>{({ key }) => <div key={key}>{key}</div>}</List.Items>
          </List.Scroll>
        </List.Frame>
      </InModal>,
    ],
    [
      "a text input in a modal",
      <InModal key="input">
        <Input.Text value="Value" onChange={nothing} />
      </InModal>,
    ],
    [
      "tabs",
      <Tabs.Frame key="tabs" value="a" onChange={nothing}>
        <p>{SHOWN}</p>
        <Tabs.Selector>
          <Tabs.Tab itemKey="a">A</Tabs.Tab>
        </Tabs.Selector>
      </Tabs.Frame>,
    ],
    [
      "a tooltip",
      <Tooltip.Frame key="tooltip" anchor={document.body}>
        {SHOWN}
      </Tooltip.Frame>,
    ],
  ])("should not loop when a resize callback renders %s", async (_, content) => {
    const loops = watchLoops();
    const { getByRole, getByText, getByTestId } = await renderThemed(
      <Page>{content}</Page>,
    );
    await expect.element(getByTestId("box")).toHaveAttribute("data-width", "50");
    getByRole("button", { name: "Open" })
      .element()
      .dispatchEvent(new MouseEvent("click", { bubbles: true }));
    await expect.element(getByText(SHOWN)).toBeInTheDocument();
    await expect.element(getByTestId("box")).toHaveAttribute("data-width", "80");
    await scheduler.nextFrame();
    await scheduler.nextFrame();
    expect(loops).toEqual([]);
  });

  it("should report the first size and each new size of an element", async () => {
    const el = document.createElement("div");
    document.body.append(el);
    const onResize = vi.fn();
    const observer = createResizeObserver(onResize);
    onTestFinished(() => {
      observer.disconnect();
      el.remove();
    });
    observer.observe(el);
    await expect.poll(() => onResize.mock.calls.length).toBe(1);
    el.style.height = "40px";
    await expect.poll(() => onResize.mock.calls.length).toBe(2);
  });

  it.each(["disconnect", "unobserve"] as const)(
    "should not start to observe an element after %s",
    async (stop) => {
      const el = document.createElement("div");
      document.body.append(el);
      onTestFinished(() => el.remove());
      const onResize = vi.fn();
      const observer = createResizeObserver(onResize);
      onTestFinished(() => observer.disconnect());
      observer.observe(el);
      observer[stop](el);
      await scheduler.nextFrame();
      await scheduler.nextFrame();
      expect(onResize).not.toHaveBeenCalled();
    },
  );
});

// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Keepout } from "@/schematic/keepout";

/** createNode puts a node on the page with a name above it and a badge beside it. */
const createNode = (nameTop = -20): { el: HTMLElement; name: HTMLElement } => {
  const el = document.createElement("div");
  el.className = "react-flow__node";
  el.style.cssText =
    "position: absolute; left: 0; top: 40px; width: 50px; height: 50px";
  const slot = document.createElement("div");
  slot.className = "pluto-grid__item";
  const name = document.createElement("span");
  name.className = "pluto-symbol__label";
  name.style.cssText = `position: absolute; left: 0; top: ${nameTop}px; width: 40px; height: 16px`;
  slot.append(name);
  const badgeSlot = document.createElement("div");
  badgeSlot.className = "pluto-grid__item";
  const badge = document.createElement("span");
  badge.style.cssText =
    "position: absolute; left: 60px; top: 0; width: 12px; height: 12px";
  badgeSlot.append(badge);
  el.append(slot, badgeSlot);
  document.body.append(el);
  return { el, name };
};

/** addScale gives the node the room of a scale, 5 px right of its body. */
const addScale = (el: HTMLElement): void => {
  const scale = document.createElement("div");
  scale.className = Keepout.SCALE_CLASS;
  scale.style.cssText =
    "position: absolute; left: 55px; top: 0; width: 36px; height: 50px";
  el.append(scale);
};

/** createFrames holds each read the store schedules until run is called. */
const createFrames = () => {
  const reads: Array<() => void> = [];
  return {
    frame: (read: () => void) => reads.push(read),
    run: () => {
      for (const r of reads.splice(0)) r();
    },
    count: () => reads.length,
  };
};

describe("Keepout.extentOf", () => {
  afterEach(() => document.body.replaceChildren());

  it("should read how far a wide name reaches past each side", () => {
    const { el, name } = createNode();
    name.style.left = "-30px";
    name.style.width = "110px";
    expect(Keepout.extentOf(el)).toEqual({ above: 20, below: 0, left: 30, right: 30 });
  });

  it("should not widen a node for a badge, which comes and goes with live data", () => {
    const { el } = createNode();
    expect(Keepout.extentOf(el)).toMatchObject({ left: 0, right: 0 });
  });

  it("should widen a node by the scale beside it", () => {
    const { el } = createNode();
    addScale(el);
    expect(Keepout.extentOf(el)).toEqual({ above: 20, below: 0, left: 0, right: 41 });
  });

  it("should read how far the frame of a group reaches past each side", () => {
    const { el } = createNode();
    const frame = document.createElement("div");
    frame.className = Keepout.FRAME_CLASS;
    frame.style.cssText = "position: absolute; inset: -25px -7px 0 -12px";
    el.append(frame);
    expect(Keepout.extentOf(el)).toEqual({ above: 25, below: 0, left: 12, right: 7 });
  });

  it("should read how far the name of a container reaches past each side", () => {
    const { el } = createNode();
    const name = document.createElement("div");
    name.className = Keepout.NAME_CLASS;
    name.style.cssText = "position: absolute; left: 0; top: -28px; width: 70px";
    name.style.height = "20px";
    el.append(name);
    expect(Keepout.extentOf(el)).toEqual({ above: 28, below: 0, left: 0, right: 20 });
  });

  it.each([1, 1.8])(
    "should keep the same room for a placed control icon at a scale of %s",
    (scale) => {
      const { el } = createNode();
      const slot = document.createElement("div");
      slot.className = "pluto-grid__item";
      const icon = document.createElement("div");
      icon.className = "pluto-control-icon";
      icon.style.cssText =
        "position: absolute; left: 54px; top: 32px; width: 20px; height: 20px;" +
        `transform-origin: center left; scale: ${scale}`;
      slot.append(icon);
      el.append(slot);
      const room = { above: 20, below: 2, left: 0, right: 24 };
      expect(Keepout.extentOf(el)).toEqual(room);
    },
  );
});

const NAME = box.construct({ x: 0, y: -20 }, { width: 40, height: 16 });

describe("Keepout.createStore", () => {
  afterEach(() => document.body.replaceChildren());

  it("should read the name of a reported node on the next frame", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    store.report("a", createNode().el);
    expect(store.get().has("a")).toBe(false);
    frames.run();
    expect(store.get().get("a")).toEqual([{ box: NAME, drawing: false }]);
  });

  it("should distinguish a drawing from a name in the same box", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const { el, name } = createNode();
    store.report("a", el);
    frames.run();
    const frame = document.createElement("div");
    frame.className = "pluto-custom-drawing__frame";
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.style.cssText = name.style.cssText;
    frame.append(svg);
    name.replaceWith(frame);
    store.report("a", el);
    frames.run();
    expect(store.get().get("a")).toEqual([{ box: NAME, drawing: true }]);
  });

  it("should read many reports in one frame and notify once", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const onChange = vi.fn();
    store.subscribe(onChange);
    const a = createNode().el;
    store.report("a", a);
    store.report("a", a);
    store.report("b", createNode().el);
    expect(frames.count()).toBe(1);
    frames.run();
    expect(onChange).toHaveBeenCalledTimes(1);
    expect([...store.get().keys()]).toEqual(["a", "b"]);
  });

  it("should not notify when a box drifts less than half a pixel", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const onChange = vi.fn();
    store.subscribe(onChange);
    const { el, name } = createNode();
    store.report("a", el);
    frames.run();
    name.style.top = "-19.7px";
    store.report("a", el);
    frames.run();
    expect(onChange).toHaveBeenCalledTimes(1);
    name.style.top = "-18px";
    store.report("a", el);
    frames.run();
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should read a scale as a part of the drawing, which its own pipes may meet", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const { el } = createNode();
    addScale(el);
    store.report("a", el);
    frames.run();
    expect(store.get().get("a")).toEqual([
      { box: NAME, drawing: false },
      {
        box: box.construct({ x: 55, y: 0 }, { width: 36, height: 50 }),
        drawing: true,
      },
    ]);
  });

  it("should read each support of a tank", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const { el } = createNode();
    const legs = document.createElement("div");
    legs.className = "pluto-tank__support";
    legs.style.cssText =
      "position: absolute; left: -8px; top: 50px; width: 66px; height: 18px";
    el.append(legs);
    store.report("a", el);
    frames.run();
    expect(store.get().get("a")).toEqual([
      { box: NAME, drawing: false },
      {
        box: box.construct({ x: -8, y: 50 }, { width: 66, height: 18 }),
        drawing: false,
      },
    ]);
  });

  describe("readouts", () => {
    const createReadout = (el: HTMLElement): HTMLElement => {
      const slot = document.createElement("div");
      slot.className = "pluto-grid__item";
      const readout = document.createElement("div");
      readout.className = "pluto-symbol__readout";
      readout.style.cssText =
        "position: absolute; left: 10px; top: 60px; width: 30px; height: 14px";
      slot.append(readout);
      el.append(slot);
      return readout;
    };
    const setup = () => {
      const frames = createFrames();
      const store = Keepout.createStore(frames.frame);
      const { el } = createNode();
      const readout = createReadout(el);
      const read = (): void => {
        store.report("a", el);
        frames.run();
      };
      read();
      const onChange = vi.fn();
      const onItems = vi.fn();
      store.subscribe(onChange);
      store.subscribeItems(onItems);
      return { store, readout, read, onChange, onItems };
    };

    it("should hold a readout apart from the parts that lines avoid", () => {
      const { store } = setup();
      expect(store.get().get("a")).toEqual([{ box: NAME, drawing: false }]);
      expect(store.readouts().get("a")).toEqual(
        box.construct({ x: 10, y: 60 }, { width: 30, height: 14 }),
      );
    });

    it("should notify only the listeners of readouts when one moves", () => {
      const { store, readout, read, onChange, onItems } = setup();
      read();
      expect(onItems).not.toHaveBeenCalled();
      readout.style.left = "20px";
      read();
      expect(onItems).toHaveBeenCalledTimes(1);
      expect(onChange).not.toHaveBeenCalled();
      const b = store.readouts().get("a");
      expect(b != null && box.left(b)).toBe(20);
    });

    it("should forget a readout that hides or whose node is deleted", () => {
      const { store, readout, read, onItems } = setup();
      const slot = readout.parentElement;
      readout.remove();
      read();
      expect(store.readouts().has("a")).toBe(false);
      slot?.append(readout);
      read();
      expect(store.readouts().has("a")).toBe(true);
      store.delete("a");
      expect(store.readouts().has("a")).toBe(false);
      expect(onItems).toHaveBeenCalledTimes(3);
    });
  });

  describe("refits", () => {
    it("should count a refit and notify, also when no box changes", () => {
      const frames = createFrames();
      const store = Keepout.createStore(frames.frame);
      const { el } = createNode();
      store.report("a", el);
      frames.run();
      expect(store.refits()).toBe(0);
      const onItems = vi.fn();
      store.subscribeItems(onItems);
      store.refit("a");
      expect(store.refits()).toBe(0);
      frames.run();
      expect(store.refits()).toBe(1);
      expect(onItems).toHaveBeenCalledTimes(1);
      store.report("a", el);
      frames.run();
      expect(store.refits()).toBe(1);
      expect(onItems).toHaveBeenCalledTimes(1);
    });

    it("should count the refits of many nodes in one frame once", () => {
      const frames = createFrames();
      const store = Keepout.createStore(frames.frame);
      store.report("a", createNode().el);
      store.report("b", createNode().el);
      store.refit("a");
      store.refit("b");
      expect(frames.count()).toBe(1);
      frames.run();
      expect(store.refits()).toBe(1);
    });

    it("should skip a node that nobody reported, or that is gone", () => {
      const frames = createFrames();
      const store = Keepout.createStore(frames.frame);
      store.refit("a");
      store.report("b", createNode().el);
      store.delete("b");
      store.refit("b");
      frames.run();
      expect(store.refits()).toBe(0);
    });
  });

  describe("icons", () => {
    const setup = (className: string, style: string) => {
      const frames = createFrames();
      const store = Keepout.createStore(frames.frame);
      const { el } = createNode();
      const slot = document.createElement("div");
      slot.className = "pluto-grid__item";
      const icon = document.createElement("div");
      icon.className = className;
      icon.style.cssText = `position: absolute; left: 15px; top: 60px; width: 20px; height: 20px; ${style}`;
      slot.append(icon);
      el.append(slot);
      const onItems = vi.fn();
      store.subscribeItems(onItems);
      const read = (): void => {
        store.report("a", el);
        frames.run();
      };
      read();
      return { store, slot, icon, read, onItems };
    };
    const ICON = box.construct({ x: 15, y: 60 }, { width: 20, height: 20 });

    it.each([
      ["in control", "pluto-control-icon"],
      ["while a person edits", "pluto-symbol-control-icon"],
    ])("should hold an icon %s apart from the parts that lines avoid", (_, name) => {
      const { store } = setup(name, "");
      expect(store.get().get("a")).toEqual([{ box: NAME, drawing: false }]);
      expect(store.icons().get("a")).toEqual(ICON);
    });

    it("should read a scaled icon at a scale of one", () => {
      const { store, onItems, icon, read } = setup("pluto-control-icon", "");
      icon.style.transformOrigin = "top center";
      icon.style.scale = "1.8";
      read();
      expect(store.icons().get("a")).toEqual(ICON);
      expect(onItems).toHaveBeenCalledTimes(1);
    });

    it("should read the room of an icon that does not show", () => {
      const { store } = setup("pluto-control-icon__room", "");
      expect(store.icons().get("a")).toEqual(ICON);
    });

    it("should ignore a hidden icon that shows for a moment", () => {
      const { store } = setup(
        "pluto-control-icon pluto-symbol-control-icon--outside",
        "",
      );
      expect(store.icons().has("a")).toBe(false);
    });

    it("should ignore an icon that is on no side", () => {
      const { store, slot, icon, read, onItems } = setup("pluto-control-icon", "");
      slot.replaceWith(icon);
      read();
      expect(store.icons().has("a")).toBe(false);
      expect(onItems).toHaveBeenCalledTimes(2);
    });

    it("should forget the icon of a deleted node", () => {
      const { store, onItems } = setup("pluto-control-icon", "");
      store.delete("a");
      expect(store.icons().has("a")).toBe(false);
      expect(onItems).toHaveBeenCalledTimes(2);
    });
  });

  it("should forget a node when it is deleted", () => {
    const frames = createFrames();
    const store = Keepout.createStore(frames.frame);
    const onChange = vi.fn();
    const { el } = createNode();
    store.report("a", el);
    frames.run();
    store.subscribe(onChange);
    store.report("a", el);
    store.delete("a");
    store.delete("a");
    frames.run();
    expect(store.get().has("a")).toBe(false);
    expect(onChange).toHaveBeenCalledTimes(1);
  });
});

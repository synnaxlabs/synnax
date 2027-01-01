// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, control } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { control as aetherControl } from "@/telem/control/aether";
import { type Config, EMPTY, Store, userKeysOf } from "@/telem/control/parts/store";

const SELF = "schematic";
const ORANGE = color.construct("#E9A23B");
const BLUE = color.construct("#20A4F3");
const CONFIG: Config = {
  picked: {},
  users: new Map([["u1", "Ada"]]),
};
/** What the subject of a schematic that a user has open says about itself. */
const ADA = {
  name: "Engine (ada)",
  source: { type: "schematic", key: "engine" },
  owner: { type: "user", key: "u1" },
};

const held = (
  resource: number,
  key: string,
  authority = 100,
  subject: Partial<aetherControl.HeldState["subject"]> = {},
): aetherControl.HeldState => ({
  resource,
  authority,
  subject: { key, name: key, group: 0, ...subject },
  subjectColor: ORANGE,
  mine: key === SELF,
  ownAuthority: 1,
});

describe("telem/control/parts/Store", () => {
  let store: Store;
  beforeEach(() => {
    vi.useFakeTimers();
    store = new Store();
    store.register("valve", { name: "XV-2", channels: [1] });
    store.register("pump", { name: "P-10", channels: [2, 3] });
    store.update(CONFIG, []);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  describe("holder", () => {
    it("should show an automation with its name and color", () => {
      store.update(CONFIG, [held(1, "purge")]);
      expect(store.get("valve").holder).toEqual({
        key: "purge",
        colorKey: "purge",
        name: "purge",
        person: false,
        mine: false,
        absolute: false,
        authority: 100,
        color: ORANGE,
      });
    });

    it("should show another schematic as the user behind it", () => {
      store.update(CONFIG, [held(1, "other", 1, ADA)]);
      expect(store.get("valve").holder).toMatchObject({ name: "Ada", person: true });
    });

    it("should name a schematic by its subject while its user is not known", () => {
      store.update({ ...CONFIG, users: new Map() }, [held(1, "other", 1, ADA)]);
      const before = store.get("valve");
      expect(before.holder).toMatchObject({ name: ADA.name, person: true });
      store.update(CONFIG, [held(1, "other", 1, ADA)]);
      const after = store.get("valve");
      expect(after.holder?.name).toEqual("Ada");
      expect(after.changes).toEqual(before.changes);
    });

    it.each([
      ["a script", undefined],
      ["a task", { type: "task", key: "281543696187393" }],
    ])("should show %s of a user as an automation", (_, source) => {
      const subject = { ...ADA, name: "Purge", source };
      store.update(CONFIG, [held(1, "purge", 1, subject)]);
      expect(store.get("valve").holder).toMatchObject({ name: "Purge", person: false });
    });

    it("should show a holder at zero authority as nobody", () => {
      store.update(CONFIG, [held(1, "purge", 0)]);
      expect(store.get("valve").holder).toBeNull();
      expect(store.getGroups()).toEqual([]);
    });

    it("should be mine only with every channel of the part", () => {
      store.update(CONFIG, [held(2, SELF)]);
      expect(store.get("pump").holder).toBeNull();
      store.update(CONFIG, [held(2, SELF), held(3, "purge")]);
      expect(store.get("pump").holder?.key).toEqual("purge");
      store.update(CONFIG, [held(2, SELF), held(3, SELF)]);
      expect(store.get("pump").holder?.mine).toBe(true);
    });

    it("should give this schematic a color only when a person picks one", () => {
      store.update(CONFIG, [held(1, SELF)]);
      expect(store.get("valve").holder?.color).toBeUndefined();
      store.update({ ...CONFIG, picked: { [SELF]: ORANGE } }, [held(1, SELF)]);
      expect(store.get("valve").holder?.color).toEqual(ORANGE);
    });

    it("should find the picked color of a schematic by its source", () => {
      const picked = { [ADA.source.key]: BLUE };
      store.update({ ...CONFIG, picked }, [held(1, "other", 1, ADA)]);
      expect(store.get("valve").holder).toMatchObject({
        colorKey: ADA.source.key,
        color: BLUE,
      });
    });

    it("should keep the snapshot of a part that did not change", () => {
      store.update(CONFIG, [held(1, "purge")]);
      const before = store.get("valve");
      const onChange = vi.fn();
      store.subscribe(onChange);
      store.update(CONFIG, [held(1, "purge")]);
      expect(onChange).not.toHaveBeenCalled();
      store.update(CONFIG, [held(1, "purge"), held(2, "purge")]);
      expect(onChange).toHaveBeenCalledOnce();
      expect(store.get("valve")).toBe(before);
    });

    it("should forget a part that unmounts", async () => {
      const remove = store.register("heater", { name: "H-1", channels: [1] });
      store.update(CONFIG, [held(1, "purge")]);
      remove();
      await vi.advanceTimersByTimeAsync(0);
      expect(store.get("heater")).toBe(EMPTY);
    });
  });

  describe("loss", () => {
    it("should report a part that another took", () => {
      store.update(CONFIG, [held(1, SELF)]);
      store.update(CONFIG, [held(1, "purge")]);
      expect(store.get("valve")).toMatchObject({ lost: true, changes: 1 });
    });

    it("should end the loss when a person saw it", () => {
      store.update(CONFIG, [held(1, SELF)]);
      store.update(CONFIG, [held(1, "purge")]);
      store.acknowledge(["valve"]);
      expect(store.get("valve").lost).toBe(false);
    });

    it("should end the loss when the part is free or mine again", () => {
      for (const next of [[], [held(1, SELF)]]) {
        store.update(CONFIG, [held(1, SELF)]);
        store.update(CONFIG, [held(1, "purge")]);
        store.update(CONFIG, next);
        expect(store.get("valve").lost).toBe(false);
      }
    });

    it("should not report a part that this schematic returned", () => {
      store.update(CONFIG, [held(1, SELF)]);
      store.update(CONFIG, [{ ...held(1, "purge"), ownAuthority: 0 }]);
      expect(store.get("valve").lost).toBe(false);
      store.update(CONFIG, [held(1, SELF)]);
      store.update(CONFIG, [held(1, "purge")]);
      expect(store.get("valve").lost).toBe(true);
    });

    it("should not report a part while the schematic releases every part", () => {
      store.update(CONFIG, [held(1, SELF)]);
      store.expectReturn();
      store.update(CONFIG, [held(1, "purge")]);
      expect(store.get("valve").lost).toBe(false);
      store.update(CONFIG, [held(1, SELF)]);
      store.update(CONFIG, [held(1, "purge")]);
      expect(store.get("valve").lost).toBe(true);
    });

    it("should count no change for the first holder it reads", async () => {
      store.update(CONFIG, [held(1, "purge")]);
      store.register("heater", { name: "H-1", channels: [1] });
      await vi.advanceTimersByTimeAsync(0);
      expect(store.get("heater").changes).toEqual(0);
    });
  });

  describe("blocked", () => {
    it.each([
      ["a free part", [], false],
      ["a part of this schematic", [held(1, SELF)], false],
      ["a holder with more authority", [held(1, "purge", 2)], true],
      ["a holder with equal authority", [held(1, "purge", 1)], true],
      ["a holder at zero authority", [held(1, "purge", 0)], false],
    ])("should answer for %s", (_, states, blocked) => {
      store.update(CONFIG, states);
      expect(store.isBlocked("valve")).toBe(blocked);
    });

    it("should compare with what this schematic commands the part with", () => {
      const holder = held(1, "purge", 1);
      store.update(CONFIG, [{ ...holder, ownAuthority: 2 }]);
      expect(store.isBlocked("valve")).toBe(false);
      store.update(CONFIG, [{ ...holder, ownAuthority: 0 }]);
      expect(store.isBlocked("valve")).toBe(true);
    });

    it("should let equal authority write a shared channel", () => {
      store.setShared([1]);
      store.update(CONFIG, [held(1, "purge", 1)]);
      expect(store.isBlocked("valve")).toBe(false);
      store.update(CONFIG, [held(1, "purge", 2)]);
      expect(store.isBlocked("valve")).toBe(true);
    });

    it.each([
      ["this schematic gets the part", [held(1, SELF)], null],
      ["the part is free", [], null],
      ["another holder takes the part", [held(1, "abort", 200)], "valve"],
    ])(
      "should end the answer unless a command stays blocked when %s",
      (_, next, notice) => {
        store.update(CONFIG, [held(1, "purge", 100)]);
        store.refuse("valve");
        store.update(CONFIG, next);
        expect(store.getNotice()).toBe(notice);
      },
    );

    it("should answer a blocked command for three seconds", () => {
      store.refuse("valve");
      vi.advanceTimersByTime(2000);
      store.refuse("valve");
      vi.advanceTimersByTime(2999);
      expect(store.getNotice()).toEqual("valve");
      vi.advanceTimersByTime(1);
      expect(store.getNotice()).toBeNull();
    });

    it("should end the answer when a person points at another part", () => {
      store.refuse("valve");
      store.setPointed("valve");
      expect(store.getNotice()).toEqual("valve");
      store.setPointed("pump");
      expect(store.getNotice()).toBeNull();
    });
  });

  it.each([
    [100, 254],
    [254, 100],
  ])("should group parts held at %d and %d by the higher", (valve, pump) => {
    store.update(CONFIG, [
      held(1, "purge", valve),
      held(2, "purge", pump),
      held(3, "purge", pump),
    ]);
    const [{ holder, items }] = store.getGroups();
    expect(items).toHaveLength(2);
    expect(holder.authority).toEqual(254);
  });

  it("should tell the readers of the groups the new name of a part once", async () => {
    store.update(CONFIG, [held(1, "purge")]);
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.register("valve", { name: "XV-3", channels: [1] });
    await vi.advanceTimersByTimeAsync(0);
    expect(onChange).toHaveBeenCalledOnce();
    expect(store.getGroups()[0].items).toEqual([{ key: "valve", name: "XV-3" }]);
    store.register("valve", { name: "XV-3", channels: [1] });
    await vi.advanceTimersByTimeAsync(0);
    expect(onChange).toHaveBeenCalledOnce();
  });

  it("should show the writers of this view as one holder", () => {
    store.register("fan", { name: "F-1", channels: [5] });
    store.update(CONFIG, [
      { ...held(1, "writer-b"), mine: true },
      { ...held(5, "writer-a", control.ABSOLUTE_AUTHORITY), mine: true },
      { ...held(2, "writer-c"), mine: true },
      { ...held(3, "writer-b"), mine: true },
    ]);
    expect(
      store.getGroups().map(({ holder, items }) => [holder.absolute, items.length]),
    ).toEqual([
      [false, 2],
      [true, 1],
    ]);
  });

  it("should group the parts by holder, with absolute control apart", () => {
    store.register("heater", { name: "XV-10", channels: [4] });
    store.register("fan", { name: "F-1", channels: [5] });
    store.update(CONFIG, [
      held(1, "purge"),
      held(4, "purge"),
      held(5, "purge", control.ABSOLUTE_AUTHORITY),
      held(2, SELF),
      held(3, SELF),
    ]);
    const groups = store
      .getGroups()
      .map(({ holder, items }) => [
        holder.key,
        holder.absolute,
        items.map(({ name }) => name),
      ]);
    expect(groups).toEqual([
      [SELF, false, ["P-10"]],
      ["purge", false, ["XV-2", "XV-10"]],
      ["purge", true, ["F-1"]],
    ]);
  });
});

describe("telem/control/parts/userKeysOf", () => {
  it("should list the user of each view once, and of nothing else", () => {
    const rack = { ...ADA, owner: { type: "rack", key: "65537" } };
    const script = { ...ADA, source: undefined, owner: { type: "user", key: "u3" } };
    const grace = {
      ...ADA,
      source: { type: "table", key: "heaters" },
      owner: { type: "user", key: "u0" },
    };
    const states = [
      held(1, "a", 1, ADA),
      held(2, "a", 1, ADA),
      held(3, "b", 1, rack),
      held(4, "c", 1, script),
      held(5, "d", 1, grace),
      held(6, "e"),
    ];
    expect(userKeysOf(states)).toEqual(["u0", "u1"]);
  });
});

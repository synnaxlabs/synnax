// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Command } from "@/vis/command";

interface DraftProps extends Command.UseDraftOptions {
  target: number | null;
}

const setup = (target: number | null) => {
  const initialProps: DraftProps = { target };
  return renderHook(({ target, ...options }) => Command.useDraft(target, options), {
    initialProps,
  });
};

const sendFive = (target: number | null) => {
  const h = setup(target);
  act(() => h.result.current.edit(5));
  act(() => h.result.current.send());
  return h;
};

describe("Command.useDraft", () => {
  it("should follow the target without an edit or a send", () => {
    const { result, rerender } = setup(3);
    expect(result.current).toMatchObject({ value: 3, dirty: false });
    rerender({ target: 4 });
    expect(result.current).toMatchObject({ value: 4, dirty: false });
  });

  it("should show an edit and mark it dirty while it waits, also a repeat", () => {
    const { result } = setup(3);
    act(() => result.current.edit(5));
    expect(result.current).toMatchObject({ value: 5, dirty: true });
    act(() => result.current.edit(3));
    expect(result.current).toMatchObject({ value: 3, dirty: true });
  });

  it("should follow the target after an edit back to it", () => {
    const { result, rerender } = setup(3);
    act(() => result.current.edit(5));
    act(() => result.current.edit(3));
    rerender({ target: 4 });
    expect(result.current).toMatchObject({ value: 4, dirty: false });
  });

  it("should follow the target after it reaches an unsent edit", () => {
    const { result, rerender } = setup(3);
    act(() => result.current.edit(5));
    rerender({ target: 5 });
    rerender({ target: 6 });
    expect(result.current).toMatchObject({ value: 6, dirty: false });
  });

  it("should keep an edit that matches the target over a pending send", () => {
    const { result } = sendFive(3);
    act(() => result.current.edit(3));
    expect(result.current.value).toBe(3);
  });

  it("should keep a sent value until the target reports it", () => {
    const { result, rerender } = sendFive(3);
    expect(result.current).toMatchObject({ value: 5, dirty: true });
    rerender({ target: 3 });
    expect(result.current).toMatchObject({ value: 5, dirty: true });
    rerender({ target: 5 });
    expect(result.current).toMatchObject({ value: 5, dirty: false });
  });

  it("should show a reported value that differs from the one sent", () => {
    const { result, rerender } = sendFive(3);
    rerender({ target: 4.9999 });
    expect(result.current).toMatchObject({ value: 4.9999, dirty: false });
  });

  it("should keep following the target after a send settles", () => {
    const { result, rerender } = sendFive(3);
    rerender({ target: 5 });
    rerender({ target: 3 });
    expect(result.current).toMatchObject({ value: 3, dirty: false });
  });

  it("should show an edit over a pending send until it is discarded", () => {
    const { result } = sendFive(3);
    act(() => result.current.edit(7));
    expect(result.current.value).toBe(7);
    act(() => result.current.edit(null));
    expect(result.current).toMatchObject({ value: 5, dirty: true });
  });

  it("should settle at once when the sent value is the one the target holds", () => {
    const { result } = setup(3);
    act(() => result.current.send());
    expect(result.current).toMatchObject({ value: 3, dirty: false });
  });

  it("should stage an edit until it is sent", () => {
    const { result } = setup(3);
    expect(result.current.staged).toBe(false);
    act(() => result.current.edit(5));
    expect(result.current.staged).toBe(true);
    act(() => result.current.send());
    expect(result.current).toMatchObject({ dirty: true, staged: false });
  });

  it("should stage the value that the target already holds", () => {
    const { result } = setup(3);
    act(() => result.current.edit(3));
    expect(result.current).toMatchObject({ value: 3, dirty: true, staged: true });
    act(() => result.current.send());
    expect(result.current).toMatchObject({ value: 3, dirty: false, staged: false });
  });

  it("should drop a staged repeat when it is discarded or the target changes", () => {
    const { result, rerender } = setup(3);
    act(() => result.current.edit(3));
    act(() => result.current.edit(null));
    expect(result.current.staged).toBe(false);
    act(() => result.current.edit(3));
    rerender({ target: 4 });
    expect(result.current).toMatchObject({ value: 4, dirty: false, staged: false });
    rerender({ target: 3 });
    expect(result.current.staged).toBe(false);
  });

  it("should stage an edit back to the target over a pending send", () => {
    const { result } = sendFive(3);
    act(() => result.current.edit(3));
    expect(result.current).toMatchObject({ value: 3, dirty: true, staged: true });
  });

  it("should be dirty while a person types, until an edit or a stop", () => {
    const { result } = setup(3);
    act(() => result.current.setTyping(true));
    expect(result.current).toMatchObject({ value: 3, dirty: true, typing: true });
    act(() => result.current.setTyping(false));
    expect(result.current).toMatchObject({ dirty: false, typing: false });
    act(() => result.current.setTyping(true));
    act(() => result.current.edit(5));
    expect(result.current).toMatchObject({ value: 5, staged: true, typing: false });
  });

  describe("asked", () => {
    it("should be the value of the target until a send, and then the value sent", () => {
      const { result } = setup(3);
      expect(result.current.asked).toEqual({ value: 3, sends: 0 });
      act(() => result.current.edit(5));
      act(() => result.current.send());
      expect(result.current.asked).toEqual({ value: 5, sends: 1 });
    });

    it("should be null while an edit waits, a person types, or nothing is known", () => {
      const { result, rerender } = setup(null);
      expect(result.current.asked).toBeNull();
      rerender({ target: 3 });
      act(() => result.current.edit(5));
      expect(result.current.asked).toBeNull();
      act(() => result.current.edit(null));
      act(() => result.current.setTyping(true));
      expect(result.current.asked).toBeNull();
    });

    it("should count a second send of the same value", () => {
      const { result } = sendFive(3);
      act(() => result.current.send());
      expect(result.current.asked).toEqual({ value: 5, sends: 2 });
    });
  });

  describe("sent", () => {
    it("should be the value sent, and never what the target held before", () => {
      const { result } = setup(3);
      expect(result.current.sent).toEqual({ value: null, sends: 0, waits: false });
      act(() => result.current.edit(5));
      expect(result.current.sent.waits).toBe(false);
      act(() => result.current.send());
      expect(result.current.sent).toEqual({ value: 5, sends: 1, waits: true });
    });

    it("should end with a command of another writer, a lost control, or a new channel", () => {
      const { result, rerender } = sendFive(3);
      rerender({ target: 5 });
      expect(result.current.sent.waits).toBe(true);
      rerender({ target: 9 });
      expect(result.current.sent.waits).toBe(false);
      act(() => result.current.send());
      expect(result.current.sent.waits).toBe(true);
      rerender({ target: 9, lost: true });
      expect(result.current.sent.waits).toBe(false);
      rerender({ target: 9 });
      act(() => result.current.send());
      expect(result.current.sent.waits).toBe(true);
      rerender({ target: 9, channels: [2] });
      expect(result.current.sent.waits).toBe(false);
    });
  });

  it("should hold nothing when it sends with no value known", () => {
    const { result, rerender } = setup(null);
    act(() => result.current.send());
    expect(result.current).toMatchObject({ value: null, dirty: false });
    rerender({ target: 4 });
    expect(result.current).toMatchObject({ value: 4, dirty: false });
  });
});

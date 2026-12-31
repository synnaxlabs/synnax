// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, expectTypeOf, it, vi } from "vitest";

import { sleep } from "@/sleep";
import { TimeSpan } from "@/telem";
import { assertDefined, expectAlways, mustAt, toString, uniqueName } from "@/testutil";

describe("testutil", () => {
  describe("toString", () => {
    it("should stringify regular values normally", () => {
      expect(toString("hello")).toBe('"hello"');
      expect(toString(123)).toBe("123");
      expect(toString(true)).toBe("true");
      expect(toString(null)).toBe("null");
      expect(toString(undefined)).toBeUndefined();
    });

    it("should handle arrays", () => {
      expect(toString([1, 2, 3])).toBe("[1,2,3]");
      expect(toString(["a", "b", "c"])).toBe('["a","b","c"]');
      expect(toString([])).toBe("[]");
    });

    it("should handle objects", () => {
      expect(toString({ a: 1, b: 2 })).toBe('{"a":1,"b":2}');
      expect(toString({ nested: { value: 42 } })).toBe('{"nested":{"value":42}}');
      expect(toString({})).toBe("{}");
    });

    it("should convert bigint to string", () => {
      const bigIntValue = BigInt(123456789012345678901234567890n);
      expect(toString(bigIntValue)).toBe('"123456789012345678901234567890"');
    });

    it("should handle objects with bigint values", () => {
      const obj = {
        regular: 123,
        big: BigInt(999999999999999999999n),
        nested: {
          value: BigInt(111111111111111111111n),
        },
      };
      expect(toString(obj)).toBe(
        '{"regular":123,"big":"999999999999999999999","nested":{"value":"111111111111111111111"}}',
      );
    });

    it("should handle arrays with bigint values", () => {
      const arr = [BigInt(1n), BigInt(2n), 3, BigInt(4n)];
      expect(toString(arr)).toBe('["1","2",3,"4"]');
    });

    it("should handle mixed complex structures", () => {
      const complex = {
        id: BigInt(123n),
        data: [1, BigInt(456n), { value: BigInt(789n) }],
        metadata: {
          count: 42,
          total: BigInt(999999n),
        },
      };
      expect(toString(complex)).toBe(
        '{"id":"123","data":[1,"456",{"value":"789"}],"metadata":{"count":42,"total":"999999"}}',
      );
    });
  });

  describe("expectAlways", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    it("should call the function once per interval over the duration", async () => {
      const fn = vi.fn();
      const done = expectAlways(
        fn,
        TimeSpan.milliseconds(100),
        TimeSpan.milliseconds(20),
      );
      await vi.runAllTimersAsync();
      await done;
      expect(fn).toHaveBeenCalledTimes(5);
    });

    it("should read bare numbers as milliseconds", async () => {
      const fn = vi.fn();
      const done = expectAlways(fn, 100, 20);
      await vi.runAllTimersAsync();
      await done;
      expect(fn).toHaveBeenCalledTimes(5);
    });

    it("should wait for async functions before sleeping", async () => {
      const start = Date.now();
      const calls: number[] = [];
      const asyncFn = async () => {
        calls.push(Date.now() - start);
        await sleep.sleep(TimeSpan.milliseconds(30));
      };
      const done = expectAlways(
        asyncFn,
        TimeSpan.milliseconds(100),
        TimeSpan.milliseconds(20),
      );
      await vi.runAllTimersAsync();
      await done;
      expect(calls).toEqual([0, 50]);
    });

    it("should propagate errors from the function", async () => {
      const errorFn = vi.fn(() => {
        throw new Error("Test error");
      });
      await expect(
        expectAlways(errorFn, TimeSpan.milliseconds(50), TimeSpan.milliseconds(20)),
      ).rejects.toThrow("Test error");
      expect(errorFn).toHaveBeenCalledTimes(1);
    });

    it("should propagate errors from async functions", async () => {
      const asyncErrorFn = vi.fn(async () => {
        throw new Error("Async test error");
      });
      await expect(
        expectAlways(
          asyncErrorFn,
          TimeSpan.milliseconds(50),
          TimeSpan.milliseconds(20),
        ),
      ).rejects.toThrow("Async test error");
      expect(asyncErrorFn).toHaveBeenCalledTimes(1);
    });

    it("should use default values when not provided", async () => {
      const fn = vi.fn();
      const done = expectAlways(fn);
      await vi.runAllTimersAsync();
      await done;
      expect(fn).toHaveBeenCalledTimes(10);
    });

    it("should sleep for the interval between calls", async () => {
      const fn = vi.fn();
      const start = Date.now();
      const done = expectAlways(
        fn,
        TimeSpan.milliseconds(100),
        TimeSpan.milliseconds(30),
      );
      await vi.runAllTimersAsync();
      await done;
      expect(Date.now() - start).toBe(120);
      expect(fn).toHaveBeenCalledTimes(4);
    });

    it("should reject on the first failure instead of retrying", async () => {
      let callCount = 0;
      const fn = vi.fn(() => {
        callCount++;
        if (callCount < 3) throw new Error("Not ready yet");
      });
      await expect(
        expectAlways(fn, TimeSpan.milliseconds(80), TimeSpan.milliseconds(20)),
      ).rejects.toThrow("Not ready yet");
      expect(fn).toHaveBeenCalledTimes(1);
    });

    it("should fail when an expectation inside the function stops holding", async () => {
      let value = 0;
      const incrementer = setInterval(() => value++, 10);
      try {
        const rejects = expect(
          expectAlways(
            () => expect(value).toBeLessThan(3),
            TimeSpan.milliseconds(100),
            TimeSpan.milliseconds(20),
          ),
        ).rejects.toThrow("to be less than 3");
        await vi.advanceTimersByTimeAsync(100);
        await rejects;
      } finally {
        clearInterval(incrementer);
      }
    });
  });

  describe("assertDefined", () => {
    it("should pass a defined value through", () => {
      const value: number | undefined = 0;
      assertDefined(value);
      expect(value).toBe(0);
    });
    it("should throw the default message for null or undefined", () => {
      expect(() => assertDefined(undefined)).toThrow("expected value to be defined");
      expect(() => assertDefined(null)).toThrow("expected value to be defined");
    });
    it("should throw the given message", () => {
      expect(() => assertDefined(undefined, "button not found")).toThrow(
        "button not found",
      );
    });
  });

  describe("mustAt", () => {
    it("should return the item at the index", () => {
      expect(mustAt(["a", "b"], 1)).toBe("b");
    });
    it("should count a negative index back from the end", () => {
      expect(mustAt(["a", "b", "c"], -1)).toBe("c");
      expect(mustAt(["a", "b", "c"], -3)).toBe("a");
    });
    it("should read an array-like value", () => {
      expect(mustAt(new Float32Array([1, 2]), 0)).toBe(1);
    });
    it("should return an item that is falsy", () => {
      expect(mustAt([0], 0)).toBe(0);
    });
    it("should throw when the index is past the end", () => {
      expect(() => mustAt(["a"], 1)).toThrow("expected an item at index 1, got 1 item");
      expect(() => mustAt(["a"], -2)).toThrow(
        "expected an item at index -2, got 1 item",
      );
    });
    it("should throw for an empty array", () => {
      expect(() => mustAt([], 0)).toThrow("expected an item at index 0, got 0 items");
    });
    it("should throw for an index that is not an integer", () => {
      expect(() => mustAt(["a", "b"], 0.5)).toThrow(
        "expected an item at index 0.5, got 2 items",
      );
    });
    it("should return the item type without undefined", () => {
      const items: { key: string }[] = [{ key: "a" }];
      expectTypeOf(mustAt(items, 0)).toEqualTypeOf<{ key: string }>();
    });
  });

  describe("uniqueName", () => {
    it("should join the prefix and a unique id with an underscore", () => {
      expect(uniqueName("ch")).toMatch(/^ch_[a-zA-Z][a-zA-Z0-9]{10}$/);
    });
    it("should default the prefix to test", () => {
      expect(uniqueName()).toMatch(/^test_/);
    });
    it("should return a new name each call", () => {
      expect(uniqueName()).not.toEqual(uniqueName());
    });
  });
});

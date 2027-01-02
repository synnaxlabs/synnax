// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, test } from "vitest";

import { errors } from "@/errors";

class ErrorOne extends errors.createTyped("one") {}

class ErrorTwo extends errors.createTyped("two") {}

class SubError extends ErrorOne.sub("child") {}

const myCustomErrorEncoder = (error: errors.Typed): errors.Payload | null => {
  if (error.type !== "one") return null;
  return { type: "one", data: error.message };
};

const myCustomErrorDecoder = (encoded: errors.Payload): errors.Typed =>
  new ErrorOne(encoded.data);

describe("errors", () => {
  describe("isTypedError", () => {
    it("should return true if the error implements the TypedError interface", () => {
      const error = new ErrorOne("test");
      const fError = errors.isTyped(error);
      expect(fError).toBe(true);
      expect(error.type).toEqual("one");
    });

    it("should return false if the error does not implement the TypedError interface", () => {
      const error = new Error("rando");
      const fError = errors.isTyped(error);
      expect(fError).toBe(false);
    });
  });

  describe("encoding/decoding", () => {
    it("should encode and decode a custom error through the registry", () => {
      errors.register({
        encode: myCustomErrorEncoder,
        decode: myCustomErrorDecoder,
      });
      const error = new ErrorOne("test");
      const encoded = errors.encode(error);
      const decoded = errors.decode(encoded);
      expect(ErrorOne.matches(decoded)).toBe(true);
    });

    it("should keep one provider when the same pair registers twice", () => {
      class Twice extends errors.createTyped("twice") {}
      let calls = 0;
      const encode: errors.Encoder = () => {
        calls++;
        return null;
      };
      const decode: errors.Decoder = () => null;
      errors.register({ encode, decode });
      errors.register({ encode, decode });
      errors.encode(new Twice());
      expect(calls).toBe(1);
    });

    test("should correctly encode/decode a null error", () => {
      const encoded = errors.encode(null);
      expect(encoded.type).toEqual(errors.NONE);
      expect(encoded.data).toEqual("");
      const decoded = errors.decode(encoded);
      expect(decoded).toBeNull();
    });

    it("should correctly encode/decode an undefined error", () => {
      const encoded = errors.encode(undefined);
      expect(encoded.type).toEqual(errors.NONE);
      expect(encoded.data).toEqual("");
      const decoded = errors.decode(encoded);
      expect(decoded).toBeNull();
    });

    it("should correctly encode/decode a generic error", () => {
      const error = new Error("test");
      const encoded = errors.encode(error);
      expect(encoded.type).toEqual(errors.UNKNOWN);
      expect(encoded.data).toEqual("test");
      const decoded = errors.decode(encoded);
      expect(decoded).toBeInstanceOf(Error);
      expect((decoded as Error).message).toEqual(error.message);
    });

    it("should correctly encode/decode a string that is not an error", () => {
      const error = "test";
      const encoded = errors.encode(error);
      expect(encoded.type).toEqual(errors.UNKNOWN);
      expect(encoded.data).toEqual("test");
      const decoded = errors.decode(encoded);
      expect(errors.Unknown.matches(decoded)).toBe(true);
    });

    it("should correctly encode/decode a random object", () => {
      const error = { foo: "bar" };
      const encoded = errors.encode(error);
      expect(encoded.type).toEqual(errors.UNKNOWN);
      expect(encoded.data).toEqual(JSON.stringify(error));
      const decoded = errors.decode(encoded);
      expect(errors.Unknown.matches(decoded)).toBe(true);
    });

    it("should preserve name and stack across encode/decode for a generic Error", () => {
      const error = new TypeError("boom");
      const encoded = errors.encode(error);
      expect(encoded.name).toEqual("TypeError");
      expect(encoded.stack).toEqual(error.stack);
      const decoded = errors.decode(encoded);
      expect((decoded as Error).name).toEqual("TypeError");
      expect((decoded as Error).stack).toEqual(error.stack);
    });

    it("should preserve name and stack when a typed error round-trips through a provider", () => {
      errors.register({
        encode: myCustomErrorEncoder,
        decode: myCustomErrorDecoder,
      });
      const error = new ErrorOne("boom");
      const encoded = errors.encode(error);
      expect(encoded.name).toEqual(ErrorOne.TYPE);
      expect(encoded.stack).toEqual(error.stack);
      const decoded = errors.decode(encoded);
      expect(ErrorOne.matches(decoded)).toBe(true);
      expect((decoded as Error).stack).toEqual(error.stack);
    });

    it("should leave the decoded error untouched when the payload omits name and stack", () => {
      const decoded = errors.decode({ type: errors.UNKNOWN, data: "no native fields" });
      expect(decoded).toBeInstanceOf(Error);
      expect((decoded as Error).message).toEqual("no native fields");
    });
  });

  describe("fromUnknown", () => {
    it("should return the same Error instance when given an Error", () => {
      const original = new Error("already an error");
      const result = errors.fromUnknown(original);
      expect(result).toBe(original);
    });

    it("should preserve typed-error subclasses when given one", () => {
      const original = new ErrorOne("typed");
      const result = errors.fromUnknown(original);
      expect(result).toBe(original);
      expect(ErrorOne.matches(result)).toBe(true);
    });

    it("should preserve other Error subclasses like TypeError", () => {
      const original = new TypeError("bad type");
      const result = errors.fromUnknown(original);
      expect(result).toBe(original);
      expect(result).toBeInstanceOf(TypeError);
    });

    it.each<[string, unknown, string]>([
      [
        "wrap a string with the string as the message",
        "plain string",
        '"plain string"',
      ],
      ["wrap a number using JSON.stringify for the message", 42, "42"],
      [
        "wrap an object using JSON.stringify for the message",
        { foo: "bar", n: 1 },
        '{"foo":"bar","n":1}',
      ],
      ["fall back to String() for a BigInt", 9007199254740993n, "9007199254740993"],
      ["wrap null with a stringified message", null, "null"],
      ["fall back to String() for undefined", undefined, "undefined"],
      ["fall back to String() for a symbol", Symbol("sym"), "Symbol(sym)"],
    ])("should %s", (_, value, message) => {
      const result = errors.fromUnknown(value);
      expect(result).toBeInstanceOf(Error);
      expect(result.message).toEqual(message);
      expect(result.cause).toBe(value);
    });

    it("should fall back to String() for a function", () => {
      const value = function named() {};
      const result = errors.fromUnknown(value);
      expect(result).toBeInstanceOf(Error);
      expect(result.message).toEqual(String(value));
      expect(result.cause).toBe(value);
    });

    it("should fall back to String() when JSON.stringify throws on a circular ref", () => {
      const value: Record<string, unknown> = { name: "loop" };
      value.self = value;
      const result = errors.fromUnknown(value);
      expect(result).toBeInstanceOf(Error);
      // Plain objects without a custom toString fall through to "[object Object]".
      expect(result.message).toEqual("[object Object]");
      expect(result.cause).toBe(value);
    });
  });

  describe("matches", () => {
    it("should return true if the errors are exactly the same", () => {
      const v = new ErrorOne("test");
      expect(ErrorOne.matches(v)).toBe(true);
      const v2 = new ErrorOne("test");
      expect(v2.matches(v)).toBe(true);
    });

    it("should return false if the errors are typed and clearly different", () => {
      const e1 = new ErrorOne("test");
      const e2 = new ErrorTwo("test");
      expect(e1.matches(e2)).toBe(false);
      expect(ErrorOne.matches(e2)).toBe(false);
      expect(ErrorTwo.matches(e1)).toBe(false);
    });

    it("should return false if the error is not typed", () => {
      const e1 = new ErrorOne("test");
      const e2 = new Error("rando");
      expect(e1.matches(e2)).toBe(false);
      expect(ErrorOne.matches(e2)).toBe(false);
    });

    it("should return false if the error is not actually an error", () => {
      const e1 = new ErrorOne("test");
      const e2 = "rando";
      expect(e1.matches(e2)).toBe(false);
      expect(ErrorOne.matches(e2)).toBe(false);
    });

    it("should return false if hte error is undefined", () => {
      const e1 = new ErrorOne("test");
      const e2 = undefined;
      expect(e1.matches(e2)).toBe(false);
      expect(ErrorOne.matches(e2)).toBe(false);
    });

    it("should return true if the the matching error is a parent", () => {
      const e1 = new ErrorOne("rando");
      const e2 = new SubError("rando");
      expect(e1.matches(e2)).toBe(true);
      expect(ErrorOne.matches(e1)).toBe(true);
    });

    it("should return false if the matching error is a sub-error", () => {
      const e1 = new ErrorOne("random");
      const e2 = new SubError("random");
      expect(e2.matches(e1)).toBe(false);
      expect(SubError.matches(e1)).toBe(false);
    });
  });

  describe("matchExact", () => {
    it("should return true when the type matches exactly", () => {
      const e = new ErrorOne("test");
      expect(ErrorOne.matchExact(e)).toBe(true);
    });

    it("should return false for a sub-error, unlike matches", () => {
      const sub = new SubError("test");
      expect(ErrorOne.matches(sub)).toBe(true);
      expect(ErrorOne.matchExact(sub)).toBe(false);
      expect(SubError.matchExact(sub)).toBe(true);
    });

    it("should return false for a different typed error", () => {
      expect(ErrorOne.matchExact(new ErrorTwo("test"))).toBe(false);
    });

    it("should return false for an untyped error, a raw string, or undefined", () => {
      expect(ErrorOne.matchExact(new Error("one"))).toBe(false);
      expect(ErrorOne.matchExact("one")).toBe(false);
      expect(ErrorOne.matchExact(undefined)).toBe(false);
    });

    it("should narrow an unknown value to the matched error", () => {
      const e: unknown = new ErrorOne("hello");
      if (!ErrorOne.matchExact(e)) throw new Error("expected an exact match");
      expect(e.type).toEqual("one");
      expect(e.message).toEqual("hello");
    });
  });
  describe("causes", () => {
    it("should yield each cause beneath the error, outermost first", () => {
      const root = new Error("root");
      const middle = new Error("middle", { cause: root });
      const top = new Error("top", { cause: middle });
      expect([...errors.causes(top)]).toEqual([middle, root]);
    });
    it("should yield nothing for an error without a cause", () => {
      expect([...errors.causes(new Error("alone"))]).toEqual([]);
    });
    it("should yield nothing for a value that is not an error", () => {
      expect([...errors.causes("not an error")]).toEqual([]);
    });
    it("should end the chain after a cause that is not an error", () => {
      const top = new Error("top", { cause: { code: 42 } });
      expect([...errors.causes(top)]).toEqual([{ code: 42 }]);
    });
    it("should stop after maxDepth causes", () => {
      const root = new Error("root");
      const middle = new Error("middle", { cause: root });
      const top = new Error("top", { cause: middle });
      expect([...errors.causes(top, 1)]).toEqual([middle]);
    });
    it("should stop when the chain links back to itself", () => {
      const a = new Error("a");
      const b = new Error("b", { cause: a });
      a.cause = b;
      expect([...errors.causes(a)]).toEqual([b]);
    });
  });
  describe("tellingCauses", () => {
    class Unreachable extends errors.createTyped("unreachable") {}
    it.each([
      ["Chromium", "Failed to fetch"],
      ["Chromium with the host", "Failed to fetch (localhost:9090)"],
      ["WebKit", "Load failed"],
      ["Firefox", "NetworkError when attempting to fetch resource."],
      ["Chromium while it reads the body", "network error"],
      ["React Native", "Network request failed"],
    ])("should leave out the text of %s beneath a typed error", (_, text) => {
      const cause = new TypeError(text);
      const err = new Unreachable("Cannot reach Core", { cause });
      const top = new Error("failed to load", { cause: err });
      expect([...errors.tellingCauses(top)]).toEqual([err]);
      expect(err.cause).toBe(cause);
    });
    it("should keep the text of a browser beneath an error with no type", () => {
      const cause = new TypeError("Failed to fetch");
      expect([...errors.tellingCauses(new Error("top", { cause }))]).toEqual([cause]);
    });
    it("should keep a cause that says more beneath a typed error", () => {
      const cause = new Error("Failed to fetch the latest version");
      const err = new Unreachable("Cannot reach Core", { cause });
      expect([...errors.tellingCauses(err)]).toEqual([cause]);
    });
    it("should stop after maxDepth causes", () => {
      const middle = new Error("middle", { cause: new Error("root") });
      const top = new Error("top", { cause: middle });
      expect([...errors.tellingCauses(top, 1)]).toEqual([middle]);
    });
  });
  describe("isFetchFailure", () => {
    it.each([
      [new TypeError("Failed to fetch"), true],
      [new TypeError("network error"), true],
      [new Error("Failed to fetch"), false],
      [new TypeError("x is not a function"), false],
    ])("should report %s as %s", (err, expected) => {
      expect(errors.isFetchFailure(err)).toBe(expected);
    });
  });
  describe("joinMessages", () => {
    it.each([
      [["disk is full", "no space"], "disk is full: no space"],
      [["The disk is full.", "no space left"], "The disk is full. No space left"],
      [["Is the disk full?", "no space", "1 MB"], "Is the disk full? No space: 1 MB"],
      [["", "no space", ""], "no space"],
      [["The disk is full.\r\n", " ", "no space "], "The disk is full. No space"],
      [[], ""],
    ])("should join %j as %j", (messages, text) => {
      expect(errors.joinMessages(messages)).toBe(text);
    });
  });
});

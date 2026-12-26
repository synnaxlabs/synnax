// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

const factory = new telemTest.TestFactory();

/** Creates a sink and its spec. */
const sink =
  <V>(specOf: (sink: telemTest.TestSink<V>) => telem.Spec) =>
  () => {
    const instance = telemTest.sink<V>();
    onTestFinished(() => instance.cleanup());
    return { instance, spec: specOf(instance) };
  };

/** Creates a source of the value, and its spec. */
const source =
  <V>(specOf: (source: telemTest.TestSource<V>) => telem.Spec, value: V) =>
  () => {
    const instance = telemTest.source(value);
    onTestFinished(() => instance.cleanup());
    return { instance, spec: specOf(instance) };
  };

describe("TestFactory", () => {
  it("should have the test type", () => {
    expect(factory.type).toEqual("test");
  });

  it.each([
    ["sink", "boolean", sink(telemTest.booleanSinkSpec)],
    ["sink", "number", sink(telemTest.numberSinkSpec)],
    ["sink", "string", sink(telemTest.stringSinkSpec)],
    ["source", "boolean", source(telemTest.booleanSourceSpec, true)],
    ["source", "number", source(telemTest.numberSourceSpec, 1)],
    ["source", "string", source(telemTest.stringSourceSpec, "a")],
  ])(
    "should find each %s by its %s spec until its cleanup",
    (variant, valueType, create) => {
      const [a, b] = [create(), create()];
      expect(a.spec).toEqual({
        type: `test-${variant}`,
        variant,
        valueType,
        props: { testId: a.instance.id },
      });
      expect(factory.create(a.spec)).toBe(a.instance);
      a.instance.cleanup();
      expect(factory.create(a.spec)).toBeNull();
      expect(factory.create(b.spec)).toBe(b.instance);
    },
  );

  it.each([
    ["no test ID", { props: {} }],
    ["no props", { props: undefined }],
    ["an ID that no instance has", { props: { testId: "none" } }],
    ["another type", { type: "other" }],
  ])("should create nothing from a spec with %s", (_, override) => {
    const { spec } = sink(telemTest.numberSinkSpec)();
    expect(factory.create({ ...spec, ...override })).toBeNull();
  });
});

describe("TestSink", () => {
  it("should hold each value it is set to, and notify once for each call", () => {
    const { instance } = sink(telemTest.numberSinkSpec)();
    const listener = vi.fn();
    instance.onChange(listener);
    expect(instance.values).toEqual([]);
    expect(instance.lastValue).toBeUndefined();
    instance.set(1);
    expect(instance.lastValue).toEqual(1);
    instance.set(2, 3);
    expect(instance.values).toEqual([1, 2, 3]);
    expect(instance.lastValue).toEqual(3);
    expect(listener).toHaveBeenCalledTimes(2);
  });

  it("should hold no value after a clear", () => {
    const { instance } = sink(telemTest.numberSinkSpec)();
    instance.set(1);
    instance.clear();
    expect(instance.values).toEqual([]);
    expect(instance.lastValue).toBeUndefined();
  });
});

describe("TestSource", () => {
  it("should give its value, and notify when it changes", () => {
    const { instance } = source<number>(telemTest.numberSourceSpec, 1)();
    const listener = vi.fn();
    instance.onChange(listener);
    expect(instance.value()).toMatchObject({ data: 1, status: telem.SUCCESS_STATUS });
    instance.setValue(2);
    expect(instance.value().data).toEqual(2);
    expect(listener).toHaveBeenCalledOnce();
  });
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, observe } from "@synnaxlabs/x";

import type { Factory } from "@/telem/aether/factory";
import {
  type NumberSink,
  type NumberSinkSpec,
  type NumberSource,
  type NumberSourceSpec,
  type Result,
  type Spec,
  type StringSink,
  type StringSinkSpec,
  type StringSourceSpec,
  success,
  type Telem,
} from "@/telem/aether/telem";

class Noop implements Telem {
  private readonly observer = new observe.Observer<void>();

  onChange(handler: observe.Handler<void>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  cleanup(): void {}
}

class NumericSink extends Noop implements NumberSink {
  static readonly TYPE = "noop-numeric-sink";

  set(): void {}

  endHold(): void {}
}

export const noopNumericSinkSpec: NumberSinkSpec = {
  type: NumericSink.TYPE,
  props: {},
  variant: "sink",
  valueType: "number",
};

class NumericSource extends Noop implements NumberSource {
  static readonly TYPE = "noop-numeric-source";

  value(): Result<number> {
    return success(0);
  }
}

export const noopNumericSourceSpec: NumberSourceSpec = {
  type: NumericSource.TYPE,
  props: {},
  variant: "source",
  valueType: "number",
};

class NoopStringSink extends Noop implements StringSink {
  static readonly TYPE = "noop-string-sink";

  set(): void {}

  endHold(): void {}
}

export const noopStringSinkSpec: StringSinkSpec = {
  type: NoopStringSink.TYPE,
  props: {},
  variant: "sink",
  valueType: "string",
};

class StringSource extends Noop implements StringSource {
  static readonly TYPE = "noop-string-source";

  value(): Result<string> {
    return success("");
  }
}

export const noopStringSourceSpec: StringSourceSpec = {
  type: StringSource.TYPE,
  props: {},
  variant: "source",
  valueType: "string",
};

const REGISTRY: Record<string, new () => Telem> = {
  [NumericSink.TYPE]: NumericSink,
  [NoopStringSink.TYPE]: NoopStringSink,
  [NumericSource.TYPE]: NumericSource,
  [StringSource.TYPE]: StringSource,
};

export class NoopFactory implements Factory {
  type = "noop";
  create(spec: Spec): Telem | null {
    const F = REGISTRY[spec.type];
    if (F == null) return null;
    return new F();
  }
}

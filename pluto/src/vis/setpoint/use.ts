// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { Aether } from "@/aether";
import { setpoint } from "@/vis/setpoint/aether";

export interface UseProps extends Pick<
  z.input<typeof setpoint.stateZ>,
  "sink" | "source"
> {
  aetherKey: string;
}

export interface UseReturn extends Pick<z.infer<typeof setpoint.stateZ>, "value"> {
  set: (value: number) => void;
}

export const use = ({ aetherKey, sink, source }: UseProps): UseReturn => {
  const { methods, reported } = Aether.useControlled({
    aetherKey,
    type: setpoint.Setpoint.TYPE,
    schema: setpoint.stateZ,
    props: { sink, source },
    methods: setpoint.methodsZ,
    select: ({ value }) => value,
  });
  return { set: methods.set, value: reported };
};

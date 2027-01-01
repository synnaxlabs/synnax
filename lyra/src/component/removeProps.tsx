// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { record } from "@synnaxlabs/x";
import type { FC } from "react";

/**
 * @returns a component that renders WrappedComponent without the props in
 * propsToRemove.
 */
export const removeProps = <P extends object>(
  WrappedComponent: FC<P>,
  propsToRemove: string[],
): FC<P> => {
  const C = (props: P) => (
    <WrappedComponent
      {...(record.omit(props, ...(propsToRemove as (keyof P)[])) as P)}
    />
  );
  C.displayName = `RemoveProps(${WrappedComponent.displayName})`;
  return C;
};

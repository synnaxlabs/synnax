// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { type ComponentType, type ReactElement, type ReactNode, Suspense } from "react";

import { Boundary } from "@/errors/Boundary";
import type { FallbackProps } from "@/errors/Fallback";

const LOADING = <Status.Loading />;

export interface SuspenseBoundaryProps {
  /**
   * Rendered while children are suspended. Defaults to a delayed
   * {@link Status.Loading}, which stays invisible for a short wait and fades in
   * for a long one. Pass a skeleton or layout placeholder to do better, an
   * inline indicator where a centered one would not fit, or null for a region
   * that must stay empty.
   */
  loading?: ReactNode;
  /**
   * Custom fallback component rendered when a child throws. Defaults to the diagnostic
   * `<Errors.Fallback>` page. Flux retrieve errors throw an Error whose `cause` is the
   * error that the fetch failed with.
   */
  FallbackComponent?: ComponentType<FallbackProps>;
  /** Called when the boundary resets after it caught an error. */
  onReset?: () => void;
  children: ReactNode;
}

/**
 * `Errors.Boundary` + React `<Suspense>` in one consumer-facing component. Place
 * per-panel to scope independently-loadable regions of the UI: while the panel is
 * loading, `loading` shows; when a child throws, the fallback shows.
 */
export const SuspenseBoundary = ({
  loading = LOADING,
  FallbackComponent,
  onReset,
  children,
}: SuspenseBoundaryProps): ReactElement => (
  <Boundary FallbackComponent={FallbackComponent} onReset={onReset}>
    <Suspense fallback={loading}>{children}</Suspense>
  </Boundary>
);

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/Viewport.css";

import { useCombinedRefs } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useMemo,
  useRef,
} from "react";

import { CSS } from "@/css";
import { lineplot } from "@/lineplot/aether";
import { useContext, useFetchContext } from "@/lineplot/Frame";
import { Viewport as Base } from "@/viewport";

export interface ViewportProps
  extends
    PropsWithChildren,
    Omit<Base.UseProps, "initial">,
    Pick<Base.MaskProps, "onDragOver" | "onDrop" | "onDragEnter" | "onDragLeave"> {
  /** The view of the plot when it mounts. A new one resets the plot to it. */
  initial?: lineplot.PersistedView;
  /** Set while a drag that the plot area can take is in progress. */
  "data-droppable"?: true;
  /** Set while a drag that the plot area can take is over it. */
  "data-drag-over"?: true;
}

export const Viewport = ({
  ref,
  children,
  initial = lineplot.HOME_VIEW,
  onChange,
  "data-droppable": droppable,
  "data-drag-over": dragOver,
  onDragOver,
  onDrop,
  onDragEnter,
  onDragLeave,
  ...rest
}: ViewportProps): ReactElement => {
  const {
    setViewport,
    openView,
    setViewportElement,
    closeBreaks,
    selectBound,
    pointerRef,
  } = useContext("LinePlot.Viewport");
  const { loading, fetching, loadingMessage } = useFetchContext("LinePlot.Viewport");

  // A new initial view is a reset, which closes every break. The first one holds the
  // open breaks the plot mounts with.
  const initialRef = useRef(initial);
  useLayoutEffect(() => {
    if (initialRef.current !== initial) closeBreaks();
    initialRef.current = initial;
    openView(initial);
  }, [openView, initial]);
  const initialBox = useMemo(() => lineplot.viewportOf(initial), [initial]);

  const handleChange = (e: Base.UseEvent): void => {
    setViewport(e);
    onChange?.(e);
  };

  const maskProps = Base.use({
    onChange: handleChange,
    selectBound,
    initial: initialBox,
    ref,
    ...rest,
  });

  const { ref: maskRef } = maskProps;
  useLayoutEffect(() => {
    setViewportElement(maskRef.current);
    return () => setViewportElement(null);
  }, [maskRef, setViewportElement]);
  const combinedRef = useCombinedRefs(maskRef, pointerRef);

  return (
    <Base.Mask
      className={CSS.BE("line-plot", "viewport")}
      data-droppable={droppable}
      data-drag-over={dragOver}
      onDragOver={onDragOver}
      onDrop={onDrop}
      onDragEnter={onDragEnter}
      onDragLeave={onDragLeave}
      {...maskProps}
      ref={combinedRef}
    >
      {loading && (
        <Status.Loading className={CSS.BE("line-plot", "loading")}>
          <Status.Orbital />
          {loadingMessage != null && (
            <Text.Text className={CSS.BE("line-plot", "loading-message")}>
              {loadingMessage}
            </Text.Text>
          )}
        </Status.Loading>
      )}
      {!loading && fetching && (
        <Icon.Loading className={CSS.BE("line-plot", "fetching")} />
      )}
      {children}
    </Base.Mask>
  );
};

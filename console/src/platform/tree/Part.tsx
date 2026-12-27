// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/tree/Part.css";

import { resource } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Tree as Base } from "@synnaxlabs/lyra/tree";
import { Access, Synnax } from "@synnaxlabs/pluto";
import {
  type DragEvent,
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import type { Dropped } from "@/platform/tree/item";
import { movedInto, type Tier, TierContext } from "@/platform/tree/tier";

const REST_MS = 500;

export interface PartProps extends PropsWithChildren {
  /** The root of the tree in the part. */
  root: resource.ID;
  tier: Tier;
  /** Moves items from the top of another tier to the top of this one. */
  onMove: (items: Dropped[]) => Promise<void>;
  /** Runs when a drag that the part takes rests on it. */
  onDragRest?: () => void;
  className?: string;
  "aria-label"?: string;
}

/**
 * The part of a toolbar that shows one tier. It takes the items at the top of another
 * part that drop anywhere on it but on a folder, which takes them itself.
 */
export const Part = ({
  root,
  tier,
  onMove,
  onDragRest,
  className,
  children,
  ...rest
}: PartProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const [over, setOver] = useState(false);

  // An item inside a folder stays there: a drop here would silently pull it out.
  const resolve = ({ items }: Haul.DraggingState): Dropped[] | null => {
    const moved = movedInto(tier, items);
    if (moved == null || client == null) return null;
    const top = moved.every(
      ({ ancestors }) =>
        ancestors.length === 1 && resource.idsEqual(ancestors[0], root),
    );
    if (!top) return null;
    const id = moved.map(({ id }) => id);
    return Access.updateGranted({ client, id }) ? moved : null;
  };

  const dropProps = Haul.useDrop({
    type: Base.HAUL_TYPE,
    canDrop: (dragging) => {
      setOver(false);
      return resolve(dragging) != null;
    },
    // Runs only when no folder in the part takes the drag.
    onDragOver: () => setOver(true),
    onDrop: (dragging) => {
      setOver(false);
      const moved = resolve(dragging);
      if (moved == null) return [];
      handleError(async () => await onMove(moved), "Failed to move the records");
      return moved.map(({ id }) => Base.createHaulItem(resource.idToString(id)));
    },
  });
  const droppable = resolve(Haul.useDraggingState()) != null;
  const taking = droppable && over;

  // A drag that crosses from one child to another stays over the part.
  const handleDragLeave = ({ currentTarget, relatedTarget }: DragEvent) => {
    if (relatedTarget instanceof Node && currentTarget.contains(relatedTarget)) return;
    setOver(false);
  };

  const onDragRestRef = useSyncedRef(onDragRest);
  useEffect(() => {
    if (!taking) return;
    const timeout = setTimeout(() => onDragRestRef.current?.(), REST_MS);
    return () => clearTimeout(timeout);
  }, [taking, onDragRestRef]);

  return (
    <TierContext value={tier}>
      <section
        {...rest}
        {...dropProps}
        className={CSS.cls(CSS.BE("tree", "part"), className)}
        onDragLeave={handleDragLeave}
        data-droppable={droppable ? true : undefined}
        data-drag-over={taking ? true : undefined}
      >
        {children}
      </section>
    </TierContext>
  );
};

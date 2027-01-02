// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/Topology.css";

import { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useCombinedRefs, useNow, useResize } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Access, Link, Synnax } from "@synnaxlabs/pluto";
import { box, type dimensions, primitive, TimeSpan } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type KeyboardEvent,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { createCluster, type Reading, retrieveReport } from "@/feature/cluster/members";
import { Panel } from "@/feature/cluster/Panel";
import { Picture, type Target } from "@/feature/cluster/Picture";
import { Reader } from "@/feature/cluster/Reader";
import { Core } from "@/platform/core";
import { CoreLink } from "@/platform/core-link";
import { CSS } from "@/platform/css";

const B = "cluster-topology";

const ALL_LINKS = {};

/** Below this width, in pixels, the panel goes under the picture. */
const MIN_WIDTH = 800;
/** The width of the panel beside the picture, in pixels. */
const PANEL_WIDTH = 348;
/** The height of the picture over the panel, in pixels, also while it is closed. */
const NARROW_HEIGHT = 560;

/** How long the first picture waits for the linked Cores to report their own links. */
const FIRST_WAIT = TimeSpan.seconds(1);

/**
 * @returns whether to draw: once every Core has answered, or after a short wait. Each
 * answer can bring links that turn the picture, so the first ones come together.
 */
const useIsReady = (hasLinks: boolean, hasAnswers: boolean): boolean => {
  const [isReady, setIsReady] = useState(false);
  if (hasLinks && hasAnswers && !isReady) setIsReady(true);
  useEffect(() => {
    if (!hasLinks) return;
    const timeout = setTimeout(() => setIsReady(true), FIRST_WAIT.milliseconds);
    return () => clearTimeout(timeout);
  }, [hasLinks]);
  return isReady;
};

interface ReportReaderProps {
  linkKey: link.Key;
  /** Called with each new reading. */
  onChange: (key: link.Key, reading: Reading) => void;
}

/** Asks a Core about itself for as long as it is mounted. */
const ReportReader = ({ linkKey, onChange }: ReportReaderProps): null => {
  const { data, error } = Core.usePoll(retrieveReport);
  // The poll stops when the connection is lost, and keeps its last answer.
  const { variant, message, description } = Synnax.useConnectionStatus();
  const reason = primitive.isNonZero(description) ? description : message;
  const lost = variant === "error" ? reason : null;
  useEffect(
    () =>
      onChange(linkKey, {
        report: data,
        error: lost == null ? error : new Error(lost),
      }),
    [data, error, lost],
  );
  return null;
};

/** Every linked Core and every link between two of them, in one picture. */
export const Topology = (): ReactElement => {
  const { variant, status, data: links } = Link.useResultList(ALL_LINKS);
  const { data: report, error: reportError } = Core.usePoll(retrieveReport);
  const { nodeVersion, clusterKey } = Synnax.useConnectionStatus().details;
  const isConnected = Core.useConnected();
  const name = CoreLink.useHereName();
  const now = useNow(CoreLink.nextMinute);
  const isLight = Theming.use().key === Theming.SYNNAX_LIGHT.key;
  const [readings, setReadings] = useState<Record<link.Key, Reading>>({});
  const [chosen, setChosen] = useState<Target | null>(null);
  const [lit, setLit] = useState<string | null>(null);
  const [whole, setWhole] = useState<dimensions.Dimensions | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const resizeRef = useResize<HTMLDivElement>((b) => {
    // A hidden tab measures 0.
    if (box.width(b) > 0) setWhole(box.dims(b));
  });
  const ref = useCombinedRefs(rootRef, resizeRef);
  const isNarrow = whole != null && whole.width < MIN_WIDTH;
  // Under the picture, the panel can open below the edge of the window.
  useEffect(() => {
    if (!isNarrow || chosen == null) return;
    rootRef.current?.querySelector("aside")?.scrollIntoView({ block: "nearest" });
  }, [isNarrow, chosen]);
  const isUp = ({ status }: link.Link): boolean =>
    isConnected && status?.details.state === "connected";
  const isReady = useIsReady(
    links != null,
    ((report != null || reportError != null) &&
      links?.every((l) => {
        const reading = readings[l.key];
        return !isUp(l) || reading?.report != null || reading?.error != null;
      })) ??
      false,
  );
  if (variant === "error") return <Status.Summary status={status} />;
  const cluster = createCluster({
    here: { name, version: nodeVersion, cluster: clusterKey },
    reading: { report, error: reportError },
    isConnected,
    links: links ?? [],
    readings,
  });
  const isChosen =
    chosen != null &&
    (chosen.type === "core" ? cluster.members : cluster.pairs).some(
      ({ key }) => key === chosen.key,
    );
  const reserved =
    whole &&
    (isNarrow
      ? { width: whole.width, height: NARROW_HEIGHT }
      : { width: whole.width - PANEL_WIDTH, height: whole.height });
  const handleReading = (key: link.Key, { report, error }: Reading): void =>
    setReadings((prev) => ({
      ...prev,
      [key]: { report: report ?? prev[key]?.report ?? null, error },
    }));
  const handleClosed = (key: link.Key, error: Error | null): void =>
    handleReading(key, { report: null, error });
  // What had the focus in the panel goes away, and Escape must still work.
  const handlePanelChoose = (target: Target | null): void => {
    setChosen(target);
    rootRef.current?.focus({ preventScroll: true });
  };
  const handleKeyDown = (e: KeyboardEvent): void => {
    if (e.key === "Escape" && !e.defaultPrevented) setChosen(null);
  };
  return (
    <div
      ref={ref}
      tabIndex={-1}
      onKeyDown={handleKeyDown}
      className={CSS.cls(
        CSS.B(B),
        isNarrow && CSS.BM(B, "narrow"),
        isLight && CSS.BM(B, "light"),
      )}
      style={
        {
          "--console-cluster-panel-width": `${PANEL_WIDTH}px`,
          "--console-cluster-narrow-height": `${NARROW_HEIGHT}px`,
        } as CSSProperties
      }
    >
      {links?.map((l) => (
        <Reader
          key={l.key}
          linkKey={l.key}
          isConnected={isUp(l)}
          onClosed={handleClosed}
        >
          <ReportReader linkKey={l.key} onChange={handleReading} />
        </Reader>
      ))}
      {whole != null && reserved != null && links != null && isReady && (
        <>
          <Picture
            cluster={cluster}
            now={now}
            space={isChosen || isNarrow ? reserved : whole}
            reserved={reserved}
            chosen={chosen}
            lit={lit}
            onChoose={setChosen}
          />
          {isChosen && (
            <Panel
              cluster={cluster}
              links={links}
              now={now}
              chosen={chosen}
              onChoose={handlePanelChoose}
              onLit={setLit}
            />
          )}
        </>
      )}
    </div>
  );
};

/** Links another Core to this one. */
export const TopologyActions = (): ReactElement | null => {
  const canCreate = Access.useCreateGranted(link.TYPE_RESOURCE_ID);
  const openCreate = CoreLink.useCreateModal();
  if (!canCreate) return null;
  return (
    <Button.Button onClick={() => void openCreate()}>
      <Icon.Add />
      Link a Core
    </Button.Button>
  );
};

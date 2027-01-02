// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/Picture.css";

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Text } from "@synnaxlabs/lyra/text";
import type { dimensions, TimeStamp, xy } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type KeyboardEvent,
  type ReactElement,
  useId,
} from "react";

import {
  arrange,
  CORE_RADIUS,
  CORE_SIZE,
  type Edge,
  fit,
  type Picture as Arrangement,
} from "@/feature/cluster/layout";
import {
  type Cluster,
  isBroken,
  type Member,
  type Pair,
} from "@/feature/cluster/members";
import { noteOf } from "@/feature/cluster/note";
import { type Points, useGlide } from "@/feature/cluster/useGlide";
import { CSS } from "@/platform/css";

const B = "cluster-picture";

/** A Core or a link of the picture. */
export interface Target {
  type: "core" | "link";
  key: string;
}

/** The gap between the circle of a Core and a link. */
const LINK_GAP = 6;
const LINK_START = CORE_RADIUS + LINK_GAP;
/** Half the width of a link in its middle. */
const HALF_WIDTH = 0.8;
/** How far a link opens along the edge of a Core, in radians. */
const OPENING = 0.1;

const at = (x: number, y: number): string => `${x.toFixed(2)} ${y.toFixed(2)}`;

/** A flat band along the x axis that opens along the edge of both Cores. */
const bandOf = (length: number): string => {
  const x = LINK_START * Math.cos(OPENING);
  const y = LINK_START * Math.sin(OPENING);
  const inner = length - 2 * x;
  const side = (sign: number): string[] => [
    at(x, sign * y),
    at(x + inner * 0.18, sign * HALF_WIDTH),
    at(x + inner * 0.82, sign * HALF_WIDTH),
    at(length - x, sign * y),
  ];
  const [a, b] = [side(-1), side(1)];
  const edge = `A${LINK_START} ${LINK_START} 0 0 0`;
  return [
    `M${a[0]}C${a[1]} ${a[2]} ${a[3]}`,
    `${edge} ${b[3]}C${b[2]} ${b[1]} ${b[0]}${edge} ${a[0]}Z`,
  ].join("");
};

const handlePress =
  (onPress: () => void) =>
  (e: KeyboardEvent): void => {
    if (e.key !== "Enter" && e.key !== " ") return;
    e.preventDefault();
    onPress();
  };

interface LinkProps {
  pair: Pair;
  a: xy.XY;
  b: xy.XY;
  label: string;
  isChosen: boolean;
  isLit: boolean;
  onClick: () => void;
}

const Link = ({
  pair: { state, message },
  a,
  b,
  label,
  isChosen,
  isLit,
  onClick,
}: LinkProps): ReactElement => {
  const [x, y] = [b.x - a.x, b.y - a.y];
  const length = Math.hypot(x, y);
  const turn = (Math.atan2(y, x) * 180) / Math.PI;
  const broken = isBroken(state);
  const fade = useId();
  const line = `M${LINK_START} 0L${Math.max(LINK_START, length - LINK_START)} 0`;
  return (
    <g
      role="button"
      tabIndex={0}
      aria-label={`${label}: ${message}`}
      aria-pressed={isChosen}
      className={CSS.cls(
        CSS.BE(B, "link"),
        CSS.BEM(B, "link", broken ? "broken" : state === "connected" ? "up" : "off"),
        isLit && CSS.BEM(B, "link", "lit"),
        isChosen && CSS.BEM(B, "link", "chosen"),
      )}
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
      onKeyDown={handlePress(onClick)}
    >
      <linearGradient
        id={fade}
        gradientUnits="userSpaceOnUse"
        x1={LINK_START}
        x2={length - LINK_START}
        y1="0"
        y2="0"
      >
        <stop offset="0" />
        <stop offset=".38" className={CSS.BE(B, "gap")} />
        <stop offset=".62" className={CSS.BE(B, "gap")} />
        <stop offset="1" />
      </linearGradient>
      <g transform={`translate(${at(a.x, a.y)}) rotate(${turn})`}>
        <path className={CSS.BE(B, "hit")} d={line} />
        {state === "shut_down" ? (
          <path className={CSS.BE(B, "dashes")} d={line} />
        ) : (
          <path d={bandOf(length)} fill={`url(#${fade})`} />
        )}
      </g>
      {broken && (
        <text x={a.x + x / 2} y={a.y + y / 2}>
          {state === "silent" ? message : "Link down"}
        </text>
      )}
    </g>
  );
};

/** The diameters, in pixels on the screen, from which a circle holds more lines. */
const TWO_LINES = 72;
const THREE_LINES = 96;

interface CoreProps {
  member: Member;
  /** The diameter of the circle on the screen, in pixels. */
  size: number;
  at: xy.XY;
  now: TimeStamp;
  isChosen: boolean;
  onClick: () => void;
}

const Core = ({
  member,
  size,
  at,
  now,
  isChosen,
  onClick,
}: CoreProps): ReactElement => {
  const { name, state, message } = member;
  const { text, variant } = noteOf(member, now);
  const isUp = state === "connected";
  const lines = [
    { key: "state", text: isUp ? "" : message },
    { key: "note", text, variant },
  ].filter(({ text }) => text !== "");
  const room = size < TWO_LINES ? 0 : size < THREE_LINES ? 1 : 2;
  return (
    <button
      type="button"
      aria-label={[name, ...lines.map(({ text }) => text)].join(" ")}
      aria-pressed={isChosen}
      className={CSS.cls(
        CSS.BE(B, "core"),
        !isUp && CSS.BEM(B, "core", "off"),
        isChosen && CSS.BEM(B, "core", "chosen"),
      )}
      style={
        {
          "--console-cluster-x": `${at.x - CORE_RADIUS}px`,
          "--console-cluster-y": `${at.y - CORE_RADIUS}px`,
        } as CSSProperties
      }
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
    >
      <Text.Text el="span" lineClamp={2} className={CSS.BE(B, "name")}>
        {name}
      </Text.Text>
      {lines.slice(0, room).map(({ key, text, variant }) => (
        <span
          key={key}
          className={CSS.cls(
            key === "note" && CSS.BE(B, "note"),
            variant != null && CSS.BEM(B, "note", variant),
          )}
        >
          {text}
        </span>
      ))}
    </button>
  );
};

/** The room between the picture and the edge of its space. */
const INSET = 36;
/** A space of about the same shape keeps the picture, so a resize does not turn it. */
const SHAPE_STEP = 0.4;
/** In a small picture the circles shrink more than their words. */
const MAX_TEXT_SCALE = 1.3;

/** @returns the part of a space that the Cores can take. */
const insideOf = ({ width, height }: dimensions.Dimensions): dimensions.Dimensions => ({
  width: Math.max(1, width - 2 * INSET),
  height: Math.max(1, height - 2 * INSET),
});

const shapeOf = ({ width, height }: dimensions.Dimensions): number =>
  Math.exp(Math.round(Math.log(width / height) / SHAPE_STEP) * SHAPE_STEP);

/**
 * Arranges the Cores again only when they, their links, or the shape change. It is its
 * own hook so that the compiler does not also tie this slow step to each new reading.
 */
const useArrangement = (count: number, edges: Edge[], shape: number): Arrangement => {
  const params = useMemoDeepEqual({ count, edges, shape });
  return arrange(params.count, params.edges, params.shape);
};

export interface PictureProps {
  cluster: Cluster;
  now: TimeStamp;
  /** The space of the picture now. */
  space: dimensions.Dimensions;
  /** The space that the Cores are placed for. Opening the panel does not change it. */
  reserved: dimensions.Dimensions;
  chosen: Target | null;
  /** The key of a link that the pointer is on somewhere else. */
  lit: string | null;
  onChoose: (target: Target | null) => void;
}

/** Draws each Core as a circle, and each link as a line between two of them. */
export const Picture = ({
  cluster: { members, pairs },
  now,
  space,
  reserved,
  chosen,
  lit,
  onChoose,
}: PictureProps): ReactElement => {
  // The order of the keys holds when a person renames a Core, and so does the picture.
  const keys = members.map(({ key }) => key).sort();
  const edges = pairs
    .map(({ ends: [a, b] }): Edge => ({
      a: keys.indexOf(a),
      b: keys.indexOf(b),
    }))
    .sort((l, m) => l.a - m.a || l.b - m.b);
  const picture = useArrangement(keys.length, edges, shapeOf(insideOf(reserved)));
  const { points, scale } = fit(
    picture,
    insideOf({
      width: Math.min(space.width, reserved.width),
      height: Math.min(space.height, reserved.height),
    }),
  );
  const target: Points = {};
  points.forEach(({ x, y }, i) => {
    target[keys[i]] = {
      x: space.width / scale / 2 + x,
      y: space.height / scale / 2 + y,
    };
  });
  const shown = useGlide(target);
  const pointOf = (key: string): xy.XY => shown[key] ?? target[key];
  const names = new Map(members.map(({ key, name }) => [key, name]));
  const isChosen = (type: Target["type"], key: string): boolean =>
    chosen?.type === type && chosen.key === key;
  return (
    <div className={CSS.B(B)} onClick={() => onChoose(null)}>
      <div
        className={CSS.BE(B, "stage")}
        style={
          {
            "--console-cluster-scale": scale,
            "--console-cluster-text": Math.min(MAX_TEXT_SCALE, 1 / scale),
            "--console-cluster-size": `${CORE_SIZE}px`,
          } as CSSProperties
        }
      >
        <svg width={space.width / scale} height={space.height / scale}>
          {pairs.map((pair) => {
            const [a, b] = pair.ends;
            return (
              <Link
                key={pair.key}
                pair={pair}
                a={pointOf(a)}
                b={pointOf(b)}
                label={`${names.get(a)} to ${names.get(b)}`}
                isChosen={isChosen("link", pair.key)}
                isLit={lit === pair.key}
                onClick={() => onChoose({ type: "link", key: pair.key })}
              />
            );
          })}
        </svg>
        {members.map((member) => (
          <Core
            key={member.key}
            member={member}
            size={CORE_SIZE * scale}
            at={pointOf(member.key)}
            now={now}
            isChosen={isChosen("core", member.key)}
            onClick={() => onChoose({ type: "core", key: member.key })}
          />
        ))}
      </div>
    </div>
  );
};

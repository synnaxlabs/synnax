// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/text/Text.css";

import type { text } from "@synnaxlabs/x";
import {
  Children,
  type ComponentPropsWithoutRef,
  type ReactElement,
  type ReactNode,
} from "react";

import { CSS } from "@/css";
import { Flex } from "@/flex";
import type { Generic } from "@/generic";
import type { Status } from "@/status";
import { renderHighlight } from "@/text/highlight";
import { isValidElement } from "@/util";

type AnchorProps = ComponentPropsWithoutRef<"a">;

/**
 * The typeface and treatment: body prose, prose with tabular digits for numbers that
 * change, monospace code, a key cap, or a link.
 */
export type Variant = "prose" | "numeric" | "code" | "keyboard" | "link";
/** What happens to text that outruns its box. */
export type Overflow = "fade" | "clip" | "nowrap" | "wrap";

/**
 * The text-specific props {@link TextProps} adds. Text is a flex box unless `flow` is
 * set, so it also takes every {@link Flex.BoxExtensionProps} for laying out icons
 * beside a label.
 */
export interface ExtensionProps
  extends Flex.BoxExtensionProps, Pick<AnchorProps, "href" | "target" | "rel"> {
  /** The type scale step, which also picks the rendered element: p, h1, h2. */
  level?: text.Level;
  children?: ReactNode;
  /** The font weight. Defaults to the level's own. */
  weight?: text.Weight;
  /** The typeface treatment. Defaults to "prose". */
  variant?: Variant;
  /** Prefixes a scheme-less href with `https://`. */
  autoFormatHref?: boolean;
  /** The element to render when `level` does not imply one. */
  defaultEl?: Generic.ElementType;
  /** What to do with text that outruns its box. */
  overflow?: Overflow;
  /**
   * Lays the children out as running text, not as a flex row, so an inline child such
   * as {@link Code} wraps with the words.
   */
  flow?: boolean;
  /** Tints the text with a status color. */
  status?: Status.Variant;
  /** Truncates past this many lines, fading the end of the last one. */
  lineClamp?: number;
  /**
   * A search term. Tints the start of each word that a token of the term begins, with
   * words split at whitespace, '_', '-', and '.'. Applies to string children only.
   */
  highlight?: string;
}

/** Props for {@link Text}, on top of the props of the element it renders as. */
export type TextProps<E extends Generic.ElementType = "p"> = Omit<
  Generic.OptionalElementProps<E>,
  "color"
> &
  ExtensionProps;

const SCHEME_PREFIX = /^[a-z][a-z0-9+.-]*:\/\//i;
const HTTP_SECURE_SCHEME = "https://";

const formatHref = (
  href?: string,
  autoFormatHref: boolean = false,
): string | undefined => {
  if (href == null) return href;
  if (autoFormatHref && !SCHEME_PREFIX.test(href)) return HTTP_SECURE_SCHEME + href;
  return href;
};

/**
 * @returns true if the children are a lone icon, which the chassis renders in a square
 * rather than a padded pill.
 */
export const isSquare = (children: ReactNode): boolean => {
  if (Children.count(children) !== 1) {
    const parsedChildren = Children.toArray(children).filter(
      (c) => typeof c !== "boolean" && c != " ",
    );
    if (parsedChildren.length !== 1) return false;
    children = parsedChildren[0];
  }
  if (typeof children === "string") return children.length === 1;
  if (
    isValidElement(children) &&
    typeof children.props === "object" &&
    children.props != null &&
    !("children" in children.props) &&
    !("role" in children.props)
  )
    return true;

  return false;
};

/** Resolves which element a text-based component renders as. */
export const parseElement = <E extends Generic.ElementType = "p">(
  level?: text.Level,
  el?: E,
  defaultEl?: Generic.ElementType,
  variant?: Variant,
  href?: string,
): E | undefined => {
  if (el != null) return el;
  if (href != null || variant === "link") return "a" as E;
  if (defaultEl != null) return defaultEl as E;
  // HTML has no element below <small>, so tiny text renders in one too.
  if (level != null) return (level === "tiny" ? "small" : level) as E;
  return "p" as E;
};

const formatStyle = (
  base: React.CSSProperties | undefined,
  weight: text.Weight | undefined,
  lineClamp: number | undefined,
): React.CSSProperties => {
  const style: React.CSSProperties = {
    ...base,
    fontWeight: weight,
  };
  if (lineClamp != null) style.WebkitLineClamp = lineClamp;
  return style;
};

/**
 * Renders text at a step on the shared type scale. It is a flex box, so icons and a
 * label lay out inside one element with no wrapper. With `flow`, it lays out as running
 * text, so an inline {@link Code} wraps with the words.
 *
 * @example <Text.Text level="h3">Ranges</Text.Text>
 * @example <Text.Text level="p" overflow="fade"><Icon.Range />{name}</Text.Text>
 */
export const Text = <E extends Generic.ElementType = "p">({
  level = "p",
  className,
  style,
  weight,
  defaultEl,
  el,
  variant,
  overflow,
  flow = false,
  href,
  autoFormatHref,
  status,
  lineClamp,
  highlight,
  children,
  ...rest
}: TextProps<E>): ReactElement => {
  const formattedStyle = formatStyle(style, weight, lineClamp);
  return (
    <Flex.Box<E>
      direction="x"
      el={parseElement<E>(level, el, defaultEl, variant, href)}
      style={formattedStyle}
      className={CSS.cls(
        CSS.B("text"),
        variant != null && CSS.BM("text", variant),
        CSS.BM("text", level),
        overflow != null && CSS.BM("text", "overflow", overflow),
        flow && CSS.BM("text", "flow"),
        lineClamp != null && CSS.BM("text", "line-clamp"),
        status != null && CSS.M("status", status),
        className,
      )}
      square={isSquare(children)}
      gap="small"
      href={formatHref(href, autoFormatHref)}
      {...(rest as Flex.BoxProps<E>)}
    >
      {highlight != null && typeof children === "string"
        ? renderHighlight(children, highlight)
        : children}
    </Flex.Box>
  );
};

// CSS cannot keep a token whole only if it fits on a line, so its length decides. 32
// columns fit on a line of a notification, the narrowest place that shows code.
const MAX_WHOLE_COLUMNS = 32;

// The blocks of characters that Unicode gives two columns: Hangul, Chinese, Japanese,
// fullwidth forms, and emoji.
const WIDE =
  /[\u1100-\u115F\u2E80-\u303E\u3041-\uA4CF\uA960-\uA97C\uAC00-\uD7A3\uF900-\uFAFF\uFE10-\uFE19\uFE30-\uFE6F\uFF01-\uFF60\uFFE0-\uFFE6\u{16FE0}-\u{18DFF}\u{1AFF0}-\u{1B2FF}\u{1F200}-\u{1F265}\u{20000}-\u{3FFFD}\p{Emoji_Presentation}]/gu;

// macOS can give a path with each accent as its own character, so compose it first.
const countColumns = (token: string): number =>
  token.normalize().replace(WIDE, "00").length;

/** Props for {@link Code}, on top of the props of a code element. */
export interface CodeProps extends Omit<ComponentPropsWithoutRef<"code">, "children"> {
  children: string;
}

/**
 * A code token inside a sentence, such as a flag, a path, or a variable. It takes the
 * size, weight, and baseline of the text around it. A token of up to 32 characters
 * moves to the next line whole. A longer one wraps like the text around it. A wide
 * character, such as a Chinese one, counts as two. Put it in a {@link Text} with
 * `flow`, so it wraps with the words.
 *
 * @example
 * <Text.Text flow>Start the Core with <Text.Code>--insecure</Text.Code>.</Text.Text>
 */
export const Code = ({ className, children, ...rest }: CodeProps): ReactElement => (
  <code
    className={CSS.cls(
      CSS.BE("text", "code"),
      countColumns(children) <= MAX_WHOLE_COLUMNS && CSS.BEM("text", "code", "whole"),
      className,
    )}
    {...rest}
  >
    <span className={CSS.BE("text", "code-text")}>{children}</span>
  </code>
);

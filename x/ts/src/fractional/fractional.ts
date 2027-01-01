// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Ported from https://github.com/rocicorp/fractional-indexing, which is under CC0 1.0
// Universal (no rights reserved). Keys are byte-identical to the keys it generates.

const DIGITS = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";
const INT_DIGITS = DIGITS.slice(10);
const ZERO = "0";
const LAST = "z";
const HALF = INT_DIGITS.length / 2;
const SMALLEST_INTEGER = `A${ZERO.repeat(HALF)}`;

const midpoint = (a: string, b: string | null): string => {
  if (b != null && a >= b) throw new Error(`${a} >= ${b}`);
  if (a.endsWith(ZERO) || b?.endsWith(ZERO) === true) throw new Error("trailing zero");
  if (b != null && b !== "") {
    // Strip the common prefix, padding a with zeros. b cannot end inside the prefix.
    let n = 0;
    while ((a.charAt(n) || ZERO) === b.charAt(n)) n++;
    if (n > 0) return b.slice(0, n) + midpoint(a.slice(n), b.slice(n));
  }
  const digitA = a === "" ? 0 : DIGITS.indexOf(a.charAt(0));
  const digitB = b == null ? DIGITS.length : DIGITS.indexOf(b.charAt(0));
  if (digitB - digitA > 1) return DIGITS.charAt(Math.round(0.5 * (digitA + digitB)));
  if (b != null && b.length > 1) return b.slice(0, 1);
  return DIGITS.charAt(digitA) + midpoint(a.slice(1), null);
};

const integerLength = (head: string): number => {
  const i = INT_DIGITS.indexOf(head);
  if (head.length !== 1 || i === -1) throw new Error(`invalid order key head: ${head}`);
  return i < HALF ? HALF - i + 1 : i - HALF + 2;
};

const integerPart = (key: string): string => {
  const length = integerLength(key.charAt(0));
  if (length > key.length) throw new Error(`invalid order key: ${key}`);
  return key.slice(0, length);
};

const validateKey = (key: string): void => {
  if (key === SMALLEST_INTEGER) throw new Error(`invalid order key: ${key}`);
  if (key.slice(integerPart(key).length).endsWith(ZERO))
    throw new Error(`invalid order key: ${key}`);
};

const stepInteger = (x: string, step: 1 | -1): string | null => {
  const head = x.charAt(0);
  if (x.length !== integerLength(head))
    throw new Error(`invalid integer part of order key: ${x}`);
  const [overflow, carry] = step === 1 ? [DIGITS.length, ZERO] : [-1, LAST];
  let trailing = "";
  for (let i = x.length - 1; i >= 1; i--) {
    const d = DIGITS.indexOf(x.charAt(i)) + step;
    if (d !== overflow) return head + x.slice(1, i) + DIGITS.charAt(d) + trailing;
    trailing = carry + trailing;
  }
  const headIndex = INT_DIGITS.indexOf(head) + step;
  if (headIndex < 0 || headIndex >= INT_DIGITS.length) return null;
  const next = INT_DIGITS.charAt(headIndex);
  const delta = integerLength(next) - integerLength(head);
  if (delta > 0) return next + trailing + carry;
  if (delta < 0) return next + trailing.slice(1);
  return next + trailing;
};

/**
 * Generates an order key that sorts between a and b by plain string comparison. A null
 * bound is open. The arguments may come in either order.
 * @param a - The key before the new key, or null for none.
 * @param b - The key after the new key, or null for none.
 * @returns The new key.
 * @throws {Error} if a key is not valid, a equals b, or no key is left at an open end.
 */
export const keyBetween = (a: string | null, b: string | null): string => {
  if (a != null) validateKey(a);
  if (b != null) validateKey(b);
  if (a != null && b != null && a > b) [a, b] = [b, a];
  if (a == null) {
    if (b == null) return INT_DIGITS.charAt(HALF) + ZERO;
    const ib = integerPart(b);
    if (ib === SMALLEST_INTEGER) return ib + midpoint("", b.slice(ib.length));
    if (ib < b) return ib;
    const res = stepInteger(ib, -1);
    if (res == null) throw new Error("cannot decrement any more");
    return res;
  }
  const ia = integerPart(a);
  const fa = a.slice(ia.length);
  if (b == null) return stepInteger(ia, 1) ?? ia + midpoint(fa, null);
  const ib = integerPart(b);
  if (ia === ib) return ia + midpoint(fa, b.slice(ib.length));
  const i = stepInteger(ia, 1);
  if (i == null) throw new Error("cannot increment any more");
  if (i < b) return i;
  return ia + midpoint(fa, null);
};

/**
 * Generates n order keys that sort between a and b, in order from a to b. A null bound
 * is open.
 * @param a - The bound at the start of the keys, or null for none.
 * @param b - The bound at the end of the keys, or null for none.
 * @param n - The number of keys.
 * @returns The new keys, in order from a to b.
 * @throws {Error} under the same conditions as {@link keyBetween}.
 */
export const keysBetween = (
  a: string | null,
  b: string | null,
  n: number,
): string[] => {
  if (n === 0) return [];
  if (n === 1) return [keyBetween(a, b)];
  if (b == null) {
    let c = keyBetween(a, b);
    const result = [c];
    for (let i = 0; i < n - 1; i++) {
      c = keyBetween(c, b);
      result.push(c);
    }
    return result;
  }
  if (a == null) {
    let c = keyBetween(a, b);
    const result = [c];
    for (let i = 0; i < n - 1; i++) {
      c = keyBetween(a, c);
      result.push(c);
    }
    return result.reverse();
  }
  const mid = Math.floor(n / 2);
  const c = keyBetween(a, b);
  return [...keysBetween(a, c, mid), c, ...keysBetween(c, b, n - mid - 1)];
};

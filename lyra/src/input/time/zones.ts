// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HOUR_MS, MINUTE_MS, type Zone } from "@/input/time/calendar";

// Each zone with its abbreviations and the names that stand before `time`, `standard
// time`, `daylight time`, or `summer time`. An abbreviation that is also an English
// word, such as `cat` or `eat`, is left out, since it can be part of a range's name.
const ZONES: [zone: string, abbreviations: string, names: string][] = [
  ["Europe/London", "bst", "british"],
  ["Europe/Dublin", "", "irish"],
  ["Europe/Berlin", "cet cest", "central european"],
  ["Europe/Riga", "eet eest", "eastern european"],
  ["Europe/Lisbon", "", "western european"],
  ["Europe/Istanbul", "trt", "turkey,turkish"],
  ["Europe/Moscow", "msk", "moscow"],
  ["Africa/Nairobi", "", "east africa,east african"],
  ["Africa/Khartoum", "", "central africa,central african"],
  ["Africa/Johannesburg", "sast", "south africa,south african"],
  ["Africa/Lagos", "", "west africa,west african"],
  ["Australia/Adelaide", "acst acdt", "australian central"],
  ["Australia/Brisbane", "aest", ""],
  ["Australia/Sydney", "aedt", "australian eastern"],
  ["Australia/Perth", "awst", "australian western"],
  ["America/Chicago", "cst cdt", "central"],
  ["America/Denver", "mst mdt", "mountain"],
  ["America/Halifax", "ast adt", "atlantic"],
  ["America/New_York", "est edt", "eastern"],
  ["America/Los_Angeles", "pst pdt", "pacific"],
  ["America/Anchorage", "akst akdt", "alaska,alaskan"],
  ["Pacific/Honolulu", "hst", "hawaii,hawaiian"],
  ["America/St_Johns", "nst ndt", "newfoundland"],
  ["America/Sao_Paulo", "brt", "brazil,brazilian,brasilia"],
  ["America/Buenos_Aires", "", "argentina,argentinian"],
  ["America/Manaus", "amt", "amazon"],
  ["America/Caracas", "", "venezuela,venezuelan"],
  ["America/Asuncion", "pyt", "paraguay"],
  ["America/Havana", "", "cuba,cuban"],
  ["America/La_Paz", "", "bolivia,bolivian"],
  ["America/Bogota", "", "colombia,colombian"],
  ["America/Lima", "", "peru"],
  ["America/Santiago", "", "chile"],
  ["America/Montevideo", "uyt", "uruguay"],
  ["Asia/Kolkata", "ist", "india,indian"],
  ["Asia/Baghdad", "", "arabia,arabic"],
  ["Asia/Tehran", "irst irdt", "iran"],
  ["Asia/Karachi", "pkt", "pakistan"],
  ["Asia/Bangkok", "ict", "indochina"],
  ["Asia/Shanghai", "", "china,chinese"],
  ["Asia/Tokyo", "jst", "japan"],
  ["Asia/Yakutsk", "yakt", "yakutsk"],
  ["Asia/Irkutsk", "irkt", "irkutsk"],
  ["Asia/Dubai", "gst", "gulf"],
  ["Asia/Hong_Kong", "hkt", "hong kong"],
  ["Asia/Jakarta", "wib", "indonesia,western indonesian"],
  ["Asia/Makassar", "wita", "central indonesian"],
  ["Asia/Jerusalem", "idt", "israel"],
  ["Asia/Krasnoyarsk", "krat", "krasnoyarsk"],
  ["Asia/Kuala_Lumpur", "myt", "malaysia"],
  ["Asia/Singapore", "sgt", "singapore"],
  ["Asia/Seoul", "kst", "korea,korean"],
  ["Asia/Vladivostok", "vlat", "vladivostok"],
  ["Indian/Maldives", "mvt", "maldives"],
  ["Indian/Mauritius", "", "mauritius"],
  ["Pacific/Auckland", "nzst nzdt", "new zealand"],
  ["Pacific/Guam", "chst", "chamorro"],
];

const ABBREVIATIONS = new Map<string, Zone>();
const NAMES = new Map<string, Zone>();
for (const [zone, abbreviations, names] of ZONES) {
  for (const text of abbreviations.split(" "))
    if (text !== "") ABBREVIATIONS.set(text, zone);
  for (const text of names.split(",")) if (text !== "") NAMES.set(text, zone);
}

/** The zones that people name with one bare word: `1pm eastern`. */
const BARE_NAMES = new Set(["eastern", "central", "mountain", "pacific"]);

const NAME_RE = /^(.+?)(?: (?:standard|daylight|summer))? time$/;
const OFFSET_RE = /^(?:utc|gmt)\s*([+-])\s*(\d{1,2})(?::([0-5]\d))?$/;
// The sign of these names is the reverse of the offset. Intl refuses some of them.
const ETC_RE = /^etc\/gmt([+-])(\d{1,2})$/;
const MAX_OFFSET_HOURS = 14;

const offset = (sign: string, hours: string, minutes: string = "0"): Zone | null => {
  if (Number(hours) > MAX_OFFSET_HOURS) return null;
  const size = Number(hours) * HOUR_MS + Number(minutes) * MINUTE_MS;
  return sign === "+" ? size : -size;
};

const isKnown = (name: string): boolean => {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: name });
    return true;
  } catch {
    return false;
  }
};

/**
 * Reads the name of a zone: `eastern time`, `jst`, `utc+5`, or `europe/berlin`.
 * @param text - the name in lowercase.
 * @param afterTime - the name follows a time of day, so it can be an abbreviation or
 * one bare word.
 * @returns the zone, or null when the text names none.
 */
export const parseZone = (text: string, afterTime: boolean): Zone | null => {
  if (text === "utc" || text === "gmt") return 0;
  const etc = ETC_RE.exec(text);
  if (etc != null) {
    const [, sign, hours = ""] = etc;
    return offset(sign === "+" ? "-" : "+", hours);
  }
  if (text.includes("/")) return isKnown(text) ? text : null;
  const shifted = OFFSET_RE.exec(text);
  if (shifted != null) {
    const [, sign = "", hours = "", minutes] = shifted;
    return offset(sign, hours, minutes);
  }
  const name = NAME_RE.exec(text)?.[1];
  if (name != null) return NAMES.get(name) ?? null;
  if (!afterTime) return null;
  return ABBREVIATIONS.get(text) ?? (BARE_NAMES.has(text) ? NAMES.get(text)! : null);
};

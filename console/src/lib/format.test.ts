import { describe, expect, test } from "vitest";

import {
  formatContext,
  formatCount,
  formatMs,
  formatNanoUSD,
  formatPriceLine,
  formatPricePair,
  formatPricePerK,
  formatPricePerM,
  formatRelativeTime,
  formatUSD,
  formatUnitPrice,
  niceAxis,
  utcTooltip,
  type AxisUnit,
} from "./format";

const DASH = "—";

describe("formatCount", () => {
  test.each<[number | null | undefined, string]>([
    [undefined, DASH],
    [null, DASH],
    [0, "0"],
    [999, "999"],
    [9_999, "9,999"],
    [10_000, "10.0k"],
    [12_400, "12.4k"],
    [999_950, "1.0M"],
    [1_200_000, "1.2M"],
    [999_950_000, "1.0B"],
    [2_500_000_000, "2.5B"],
  ])("renders %s as %s", (input, expected) => {
    expect(formatCount(input)).toBe(expected);
  });
});

describe("formatContext", () => {
  test.each<[number | null | undefined, string]>([
    [undefined, DASH],
    [0, DASH],
    [512, "512"],
    [4_096, "4k"],
    [32_768, "33k"],
    [128_000, "128k"],
    [999_600, "1M"],
    [1_048_576, "1M"],
    [1_500_000, "1.5M"],
    [2_000_000_000, "2B"],
  ])("renders %s as %s", (input, expected) => {
    expect(formatContext(input)).toBe(expected);
  });
});

describe("formatUSD", () => {
  test.each<[number | undefined, string | null]>([
    [undefined, null],
    [Number.NaN, null],
    [0, "$0"],
    [15, "$15"],
    [150, "$150"],
    [1.2, "$1.20"],
    [1.2345678, "$1.23"],
    [0.8, "$0.80"],
    [0.125, "$0.125"],
    [0.05, "$0.05"],
    [0.0012, "$0.0012"],
    [0.0001851, "$0.000185"],
    [1e-7, "$0.0000001"],
    [1e-9, "$0.000000001"],
    [-2.5, "-$2.50"],
  ])("renders %s as %s", (input, expected) => {
    expect(formatUSD(input)).toBe(expected);
  });
});

describe("formatNanoUSD", () => {
  test.each<[number | undefined, string]>([
    [undefined, DASH],
    [0, "$0"],
    [1, "$0.000000001"],
    [345_000, "$0.000345"],
    [50_000_000, "$0.05"],
    [1_200_000_000, "$1.20"],
    [1_234_567_890, "$1.23"],
    // One cost rule: three significant digits below a dollar.
    [220_000_000, "$0.22"],
    [123_400_000, "$0.123"],
    [19_700_000, "$0.0197"],
    [17_000_000, "$0.017"],
    [3_100_000, "$0.0031"],
    [685_000, "$0.000685"],
    [-19_700_000, "-$0.0197"],
  ])("renders %s nano-USD as %s", (input, expected) => {
    expect(formatNanoUSD(input)).toBe(expected);
  });
});

describe("formatMs", () => {
  test.each<[number | undefined, string]>([
    [undefined, DASH],
    [0, "0ms"],
    [740, "740ms"],
    [999, "999ms"],
    [999.4, "999ms"],
    // The unit follows the rounded value: never "1000ms".
    [999.6, "1.00s"],
    [1000, "1.00s"],
    [2810, "2.81s"],
  ])("renders %s ms as %s", (input, expected) => {
    expect(formatMs(input)).toBe(expected);
  });
});

describe("formatPriceLine", () => {
  // The L4 price cell contract: the full pair, the dash, or Free.
  const CELL = /^(\$[\d.]+ \/ M in · \$[\d.]+ \/ M out|—|Free)$/;

  test.each<[string | undefined, string | undefined, string]>([
    ["0.00000022", "0.00000088", "$0.22 / M in · $0.88 / M out"],
    ["0.000000075", "0.0000003", "$0.075 / M in · $0.30 / M out"],
    ["0.00000022", undefined, DASH],
    [undefined, "0.00000088", DASH],
    ["not a price", "0.00000088", DASH],
    // One side is free and the other is priced: the pair, not Free.
    ["0", "0.00000088", "$0 / M in · $0.88 / M out"],
  ])("renders %s and %s as %s", (prompt, completion, expected) => {
    const line = formatPriceLine(prompt, completion);
    expect(line).toBe(expected);
    expect(line).toMatch(CELL);
  });

  // The lead price rule: Free needs both sides known and 0; one unknown side
  // makes the whole line unknown.
  test("both sides known and 0 read Free", () => {
    expect(formatPriceLine("0", "0")).toBe("Free");
  });

  test("a 0 side beside an unknown side reads the dash, not Free", () => {
    expect(formatPriceLine("0", undefined)).toBe(DASH);
    expect(formatPriceLine(undefined, "0")).toBe(DASH);
  });

  test("both sides unknown read the dash", () => {
    expect(formatPriceLine(undefined, undefined)).toBe(DASH);
  });
});

describe("niceAxis", () => {
  const UNITS: AxisUnit[] = ["count", "ms", "nanoUSD"];
  const MAXIMA = [0, 0.2, 0.4, 1, 3, 4, 7, 9_999, 10_000, 12_400, 999_950, 1_050_000, 3.7e7, 2.81e9, 4.2e11];

  test.each(UNITS.flatMap((unit) => MAXIMA.map((max) => [unit, max] as const)))(
    "%s axis to %s has distinct, plain, unclipped labels",
    (unit, max) => {
      const axis = niceAxis(max, unit);
      const labels = axis.ticks.map(axis.format);
      expect(new Set(axis.ticks).size).toBe(axis.ticks.length);
      expect(new Set(labels).size).toBe(labels.length);
      expect(axis.ticks[0]).toBe(0);
      expect(axis.ticks.at(-1)).toBe(axis.domain[1]);
      expect(axis.domain[1]).toBeGreaterThanOrEqual(max);
      expect(axis.ticks.length).toBeGreaterThanOrEqual(2);
      expect(axis.ticks.length).toBeLessThanOrEqual(6);
      for (const label of labels) {
        expect(label).not.toMatch(/e[+-]?\d/);
        expect(axis.width).toBeGreaterThanOrEqual(label.length * 6.6);
      }
    },
  );

  test("sub-millisecond latency keeps whole, distinct milliseconds", () => {
    const axis = niceAxis(0.4, "ms");
    expect(axis.ticks.map(axis.format)).toEqual(["0ms", "1ms"]);
  });

  test("latency switches to seconds with two decimals at one second", () => {
    const axis = niceAxis(2810, "ms");
    expect(axis.ticks.map(axis.format)).toEqual(["0.00s", "1.00s", "2.00s", "3.00s"]);
  });

  test("near-zero spend shows distinct nano-scale dollars, not a clipped tail", () => {
    const axis = niceAxis(4, "nanoUSD");
    expect(axis.ticks.map(axis.format)).toEqual(["$0", "$0.000000001", "$0.000000002", "$0.000000003", "$0.000000004"]);
    expect(axis.width).toBeGreaterThanOrEqual("$0.000000004".length * 6.6);
  });

  test("spend in cents keeps two decimals and whole dollars drop them", () => {
    const cents = niceAxis(37_000_000, "nanoUSD");
    expect(cents.ticks.map(cents.format)).toEqual(["$0", "$0.01", "$0.02", "$0.03", "$0.04"]);
    const dollars = niceAxis(4.2e9, "nanoUSD");
    expect(dollars.ticks.map(dollars.format)).toEqual(["$0", "$2", "$4", "$6"]);
  });

  test("tokens use one notation per axis", () => {
    const below = niceAxis(9_000, "count");
    expect(below.ticks.map(below.format)).toEqual(["0", "5k", "10k"]);
    const above = niceAxis(1_050_000, "count");
    expect(above.ticks.map(above.format)).toEqual(["0", "0.5M", "1.0M", "1.5M"]);
  });
});

describe("formatPricePerM", () => {
  test.each<[string | undefined, string | null]>([
    [undefined, null],
    ["", null],
    ["free", null],
    ["0", "$0"],
    ["2.2e-7", "$0.22"],
    ["0.0000008", "$0.80"],
    ["1.5e-5", "$15"],
    ["0.000000125", "$0.125"],
    ["1e-13", "$0.0000001"],
  ])("renders per-token %s as %s per million", (input, expected) => {
    expect(formatPricePerM(input)).toBe(expected);
  });
});

describe("formatPricePerK", () => {
  test.each<[string | undefined, string | null]>([
    [undefined, null],
    ["0", "$0"],
    ["2.58e-05", "$0.0258"],
    ["0.001", "$1"],
    ["1e-9", "$0.000001"],
  ])("renders per-unit %s as %s per thousand", (input, expected) => {
    expect(formatPricePerK(input)).toBe(expected);
  });
});

describe("formatUnitPrice", () => {
  test.each<[string | undefined, string | null]>([
    [undefined, null],
    ["0.001", "$0.001"],
    ["2", "$2"],
    ["1e-8", "$0.00000001"],
  ])("renders %s as %s", (input, expected) => {
    expect(formatUnitPrice(input)).toBe(expected);
  });
});

describe("formatPricePair", () => {
  test.each<[string | undefined, string | undefined, string | null]>([
    [undefined, undefined, null],
    ["2.2e-7", "8.8e-7", "$0.22 / M in · $0.88 / M out"],
    ["2.2e-7", undefined, "$0.22 / M in · — / M out"],
    [undefined, "1e-6", "— / M in · $1 / M out"],
    ["0", "0", "$0 / M in · $0 / M out"],
  ])("renders %s and %s as %s", (prompt, completion, expected) => {
    expect(formatPricePair(prompt, completion)).toBe(expected);
  });
});

describe("utcTooltip", () => {
  test.each<[string | null | undefined, string | undefined]>([
    [undefined, undefined],
    [null, undefined],
    ["", undefined],
    ["not-a-date", undefined],
    ["0001-01-01T00:00:00Z", undefined],
    ["2026-09-01T12:00:00Z", "2026-09-01T12:00:00.000Z"],
    ["2026-09-01T12:00:00+02:00", "2026-09-01T10:00:00.000Z"],
  ])("renders %s as %s", (input, expected) => {
    expect(utcTooltip(input)).toBe(expected);
  });
});

// A double formatted by precision falls into exponent notation below 1e-6.
// Every formatter fixes decimals instead, so no magnitude a catalog or a
// cost meter can produce reads as "1.0e-9".
test("no formatter emits exponent notation across twenty-five magnitudes", () => {
  for (let power = -12; power <= 12; power += 1) {
    const value = 1.5 * 10 ** power;
    const outputs = [
      formatUSD(value),
      formatNanoUSD(value),
      formatPricePerM(String(value)),
      formatPricePerK(String(value)),
      formatUnitPrice(String(value)),
      formatPricePair(String(value), String(value)),
      formatCount(value),
      formatContext(value),
    ];
    for (const output of outputs) {
      expect(String(output)).not.toMatch(/e[-+]/i);
    }
  }
});

// A zero-value Go time serializes as "0001-01-01T00:00:00Z". It parses to a
// finite pre-epoch instant, so without a guard it falls through the relative
// buckets and renders as a first-century calendar date ("12/31/1"). An absent
// stamp must render as absent.
test("formatRelativeTime renders an absent stamp as a dash", () => {
  expect(formatRelativeTime(undefined)).toBe(DASH);
  expect(formatRelativeTime("")).toBe(DASH);
  expect(formatRelativeTime("not-a-date")).toBe(DASH);
  expect(formatRelativeTime("0001-01-01T00:00:00Z")).toBe(DASH);
});

test("formatRelativeTime renders a real stamp relatively", () => {
  expect(formatRelativeTime(new Date().toISOString())).toBe("just now");
  const fiveMinutes = new Date(Date.now() - 5 * 60 * 1000).toISOString();
  expect(formatRelativeTime(fiveMinutes)).toBe("5m ago");
});

// A budget window resets ahead of now. The phrase must say so instead of
// reading the future instant as "just now".
test("formatRelativeTime renders a future stamp ahead", () => {
  const inFifteenHours = new Date(Date.now() + 15 * 60 * 60 * 1000).toISOString();
  expect(formatRelativeTime(inFifteenHours)).toBe("in 15h");
  const inThreeDays = new Date(Date.now() + 3 * 24 * 60 * 60 * 1000).toISOString();
  expect(formatRelativeTime(inThreeDays)).toBe("in 3d");
  const inTwentySeconds = new Date(Date.now() + 20 * 1000).toISOString();
  expect(formatRelativeTime(inTwentySeconds)).toBe("just now");
});

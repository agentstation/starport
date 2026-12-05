// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { EdgeTick } from "@/components/ui/Chart";

afterEach(cleanup);

// tick renders one EdgeTick of a three-label axis the way Recharts calls it:
// x is where Recharts placed the label, and coordinate is the tick's point.
function tick(index: number) {
  const { container } = render(
    <svg>
      <EdgeTick
        x={index === 1 ? 150 : 40}
        y={200}
        index={index}
        visibleTicksCount={3}
        payload={{ value: `t${index}`, coordinate: [0, 150, 300][index] }}
      />
    </svg>,
  );
  const text = container.querySelector("text");
  const placed = { anchor: text?.getAttribute("text-anchor"), x: text?.getAttribute("x") };
  cleanup();
  return placed;
}

// C13: the first and last time labels sit on the plot edges. A centered
// label there spills half its width past the chart and is cut, so the edge
// labels anchor at their own point, inward.
describe("EdgeTick", () => {
  it("anchors the first label by its start at its point", () => {
    expect(tick(0)).toEqual({ anchor: "start", x: "0" });
  });

  it("anchors the last label by its end at its point", () => {
    expect(tick(2)).toEqual({ anchor: "end", x: "300" });
  });

  it("centers an inner label where Recharts put it", () => {
    expect(tick(1)).toEqual({ anchor: "middle", x: "150" });
  });
});

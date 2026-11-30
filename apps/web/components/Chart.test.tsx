import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import type { DailyVolume } from "../lib/api-types";
import { BudgetBar } from "./BudgetBar";
import { VolumeChart } from "./VolumeChart";

const points = [
  { date: "2026-11-26", volume: "0", tx_count: 0 },
  { date: "2026-11-27", volume: "50000", tx_count: 1 },
  { date: "2026-11-28", volume: "100000", tx_count: 2 },
] satisfies DailyVolume[];

test("renders daily UTC sample volumes as SVG bars and lists exact values", () => {
  const markup = renderToStaticMarkup(<VolumeChart points={points} />);
  expect(markup.match(/<rect[^>]*height="(\d+)"/g)?.map((rect) => rect.match(/height="(\d+)"/)?.[1]))
    .toEqual(["0", "70", "140"]);
  expect(markup).toMatchSnapshot();
});

test("handles empty and all-zero ranges", () => {
  expect(renderToStaticMarkup(<VolumeChart points={[]} />)).toContain("No volume data.");
  const markup = renderToStaticMarkup(<VolumeChart points={points.slice(0, 1)} />);
  expect(markup).toContain('height="0"');
  expect(markup).toContain("0.000000 USDC");
});

test("keeps chart labels exact above the safe integer range", () => {
  const markup = renderToStaticMarkup(<VolumeChart points={[
    { date: "2026-11-28", volume: "90071992547409931", tx_count: 1 },
  ]} />);
  expect(markup).toContain('height="140"');
  expect(markup).toContain("90,071,992,547.409931 USDC");
});

test("stacks solid spent and striped reserved with exact accessible budget values", () => {
  const budget = { limit: "1000000", spent: "670000", reserved: "50000", available: "280000" };
  const markup = renderToStaticMarkup(<BudgetBar budget={budget} />);
  expect(markup).toContain('width="67.00%"');
  expect(markup).toContain('x="67.00%" width="5.00%"');
  expect(markup).toContain("72.00% used. Spent 0.670000 USDC, reserved 0.050000 USDC, available 0.280000 USDC");
});

test("stripes the compact bar only above 90%, including a single atomic unit over", () => {
  const budget = { limit: "100000000000000000", spent: "90000000000000000", reserved: "0", available: "10000000000000000" };
  const atThreshold = renderToStaticMarkup(<BudgetBar budget={budget} variant="compact" />);
  const overThreshold = renderToStaticMarkup(<BudgetBar budget={{ ...budget, reserved: "1", available: "9999999999999999" }} variant="compact" />);
  expect(atThreshold).not.toContain('fill="url(');
  expect(overThreshold).toContain('fill="url(');
});

test("keeps a zero limit empty and clamps geometry when used exceeds the limit", () => {
  const zero = { limit: "0", spent: "0", reserved: "0", available: "0" };
  const over = { limit: "10", spent: "8", reserved: "4", available: "0" };
  expect(renderToStaticMarkup(<BudgetBar budget={zero} />)).toContain("Budget limit is zero");
  const markup = renderToStaticMarkup(<BudgetBar budget={over} />);
  expect(markup).toContain("120.00% used");
  expect(markup).toContain('x="80.00%" width="20.00%"');
});

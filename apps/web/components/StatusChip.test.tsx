import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import { StatusChip, type Status } from "./StatusChip";

const expectedTones = {
  CREATED: "amber",
  APPROVED: "amber",
  RESERVED: "amber",
  SIGNED: "amber",
  SUBMITTED: "amber",
  SETTLED: "green",
  DENIED: "gray",
  UNKNOWN: "purple",
  FAILED: "red",
  PASS: "green",
  FAIL: "red",
  RUNNING: "amber",
} satisfies Record<Status, string>;

test.each(Object.keys(expectedTones) as Status[])("shows the label and fixed colour for %s", (status) => {
  const markup = renderToStaticMarkup(<StatusChip status={status} />);
  expect(markup).toContain(`data-tone="${expectedTones[status]}">${status}</span>`);
});

test("shows a denial reason alongside the chip", () => {
  const markup = renderToStaticMarkup(<StatusChip status="DENIED" reason="insufficient_budget" />);
  expect(markup).toContain(">insufficient_budget</span>");
});

import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import { ApiError } from "../lib/api";
import { ErrorBanner } from "./ErrorBanner";

test("announces the problem and includes the request ID for lookup", () => {
  const error = new ApiError("Try again shortly.", 409, "demo_in_progress", "trace-123", {
    title: "Demo already running",
  });
  const markup = renderToStaticMarkup(<ErrorBanner error={error} />);
  expect(markup).toContain('role="alert"');
  expect(markup).toContain("Demo already running");
  expect(markup).toContain("Try again shortly.");
  expect(markup).toContain("<code>trace-123</code>");
});

import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import { Money } from "./Money";

test.each([
  ["50000", "$0.05", "0.050000 USDC"],
  ["0", "$0.00", "0.000000 USDC"],
  ["1", "$0.00", "0.000001 USDC"],
  ["-1", "$0.00", "-0.000001 USDC"],
  ["-5000", "-$0.01", "-0.005000 USDC"],
  ["999999", "$1.00", "0.999999 USDC"],
  ["9223372036854775807", "$9,223,372,036,854.78", "9,223,372,036,854.775807 USDC"],
  ["-9223372036854775808", "-$9,223,372,036,854.78", "-9,223,372,036,854.775808 USDC"],
])("displays %s atomic units without losing precision", (units, usd, usdc) => {
  const markup = renderToStaticMarkup(<Money units={units} />);
  expect(markup).toContain(`>${usd}</span>`);
  expect(markup).toContain(`>${usdc}</span>`);
});

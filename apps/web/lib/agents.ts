import type { ApiError } from "./api";

export function parseFundingAmount(value: string) {
  const input = value.trim();
  if (!/^\d*(?:\.\d{0,6})?$/.test(input) || !/\d/.test(input)) return undefined;
  const [whole, fractional = ""] = input.split(".");
  const units = (whole + fractional.padEnd(6, "0")).replace(/^0+/, "");
  return units.length > 0 && units.length <= 18 ? units : undefined;
}

export function capabilityUnavailable(error: ApiError) {
  return error.status === 404 || error.status === 405 || error.status === 501;
}

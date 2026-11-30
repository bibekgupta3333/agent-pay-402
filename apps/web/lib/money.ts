const unitsPerDollar = 1_000_000n;
const unitsPerCent = 10_000n;
const integerFormat = new Intl.NumberFormat("en-US");

function absolute(amount: bigint) {
  return amount < 0n ? -amount : amount;
}

export function formatUsd(amount: bigint) {
  // Round ties away from zero for USD while keeping the USDC line exact.
  const roundedCents = (absolute(amount) + unitsPerCent / 2n) / unitsPerCent;
  const dollars = integerFormat.format(roundedCents / 100n);
  const cents = (roundedCents % 100n).toString().padStart(2, "0");
  const sign = amount < 0n && roundedCents > 0n ? "-" : "";
  return `${sign}$${dollars}.${cents}`;
}

export function formatUsdc(amount: bigint) {
  const magnitude = absolute(amount);
  const whole = integerFormat.format(magnitude / unitsPerDollar);
  const fraction = (magnitude % unitsPerDollar).toString().padStart(6, "0");
  return `${amount < 0n ? "-" : ""}${whole}.${fraction} USDC`;
}

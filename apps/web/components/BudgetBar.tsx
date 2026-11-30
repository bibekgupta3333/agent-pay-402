import { useId } from "react";
import type { Budget } from "../lib/api-types";
import { formatUsdc } from "../lib/money";
import styles from "./charts.module.css";

const fullBar = 10_000n;

function widthInBasisPoints(amount: bigint, limit: bigint) {
  if (limit <= 0n || amount <= 0n) return 0n;
  return amount >= limit ? fullBar : amount * fullBar / limit;
}

function percent(basisPoints: bigint) {
  const whole = basisPoints / 100n;
  const fraction = (basisPoints % 100n).toString().padStart(2, "0");
  return `${whole}.${fraction}%`;
}

type BudgetBarProps = {
  budget: Budget;
  variant?: "stacked" | "compact";
};

export function BudgetBar({ budget, variant = "stacked" }: BudgetBarProps) {
  const patternId = useId();
  const spent = BigInt(budget.spent);
  const reserved = BigInt(budget.reserved);
  const limit = BigInt(budget.limit);
  const used = spent + reserved;
  const usedWidth = widthInBasisPoints(used, limit);
  const spentWidth = widthInBasisPoints(spent, limit);
  const nearLimit = limit > 0n && used * 10n > limit * 9n;
  const compact = variant === "compact";
  const percentUsed = limit > 0n ? percent(used * fullBar / limit) : null;
  const amounts = [
    `Spent ${formatUsdc(spent)}`,
    `reserved ${formatUsdc(reserved)}`,
    `available ${formatUsdc(BigInt(budget.available))}`,
    `limit ${formatUsdc(limit)}`,
  ].join(", ");

  return (
    <div className={styles.budget}>
      <svg
        className={styles.track}
        width="100%"
        height="12"
        role="img"
        aria-label={`${percentUsed === null ? "Budget limit is zero" : `${percentUsed} used`}. ${amounts}.`}
      >
        <defs>
          <pattern id={patternId} width="6" height="6" patternUnits="userSpaceOnUse">
            <rect className={styles.spent} width="6" height="6" />
            <path className={styles.hatch} d="M-1 1L1-1M0 6L6 0M5 7L7 5" />
          </pattern>
        </defs>
        {compact ? (
          <rect
            className={nearLimit ? undefined : styles.spent}
            fill={nearLimit ? `url(#${patternId})` : undefined}
            width={percent(usedWidth)}
            height="100%"
          />
        ) : (
          <>
            <rect className={styles.spent} width={percent(spentWidth)} height="100%" />
            <rect fill={`url(#${patternId})`} x={percent(spentWidth)} width={percent(usedWidth - spentWidth)} height="100%" />
          </>
        )}
      </svg>
      {!compact && (
        <p className={styles.legend}>
          {percentUsed === null ? "Budget limit is zero" : `${percentUsed} used`} · Solid spent · Striped reserved
        </p>
      )}
    </div>
  );
}

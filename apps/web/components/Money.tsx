import { formatUsd, formatUsdc } from "../lib/money";
import styles from "./ui.module.css";

export function Money({ units, signed = false }: { units: string; signed?: boolean }) {
  const amount = BigInt(units);
  const plus = signed && amount > 0n ? "+" : "";

  return (
    <span className={styles.money}>
      <span>{plus}{formatUsd(amount)}</span>
      <span className={styles.exact}>{plus}{formatUsdc(amount)}</span>
    </span>
  );
}

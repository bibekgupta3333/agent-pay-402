import { formatUsd, formatUsdc } from "../lib/money";
import styles from "./ui.module.css";

export function Money({ units }: { units: string }) {
  const amount = BigInt(units);

  return (
    <span className={styles.money}>
      <span>{formatUsd(amount)}</span>
      <span className={styles.exact}>{formatUsdc(amount)}</span>
    </span>
  );
}

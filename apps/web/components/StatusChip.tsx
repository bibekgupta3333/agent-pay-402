import type { PaymentState } from "../lib/api-types";
import styles from "./ui.module.css";

const tones = {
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
} as const satisfies Record<PaymentState | "PASS" | "FAIL" | "RUNNING", string>;

export type Status = keyof typeof tones;

export function StatusChip({ status, reason }: { status: Status; reason?: string }) {
  return (
    <span className={styles.status}>
      <span className={styles.chip} data-tone={tones[status]}>{status}</span>
      {reason && <span className={styles.reason}>{reason}</span>}
    </span>
  );
}

import type { AgentStatus as Status } from "../../lib/api-types";
import styles from "./agents.module.css";

export function AgentStatus({ status }: { status: Status }) {
  return <span className={styles.status} data-status={status}>{status === "active" ? "Active" : "Paused"}</span>;
}

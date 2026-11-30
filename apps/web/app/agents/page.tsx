import type { Metadata } from "next";
import styles from "../shell.module.css";

export const metadata: Metadata = { title: "Agents" };

export default function AgentsPage() {
  return (
    <>
      <h1>Agents</h1>
      <p className={styles.placeholder}>Agent budgets and policies will appear here.</p>
    </>
  );
}

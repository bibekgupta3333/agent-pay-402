import type { Metadata } from "next";
import styles from "./shell.module.css";

export const metadata: Metadata = { title: "Overview" };

export default function OverviewPage() {
  return (
    <>
      <h1>Overview</h1>
      <p className={styles.placeholder}>Payment totals and recent activity will appear here.</p>
    </>
  );
}

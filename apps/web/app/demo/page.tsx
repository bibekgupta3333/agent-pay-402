import type { Metadata } from "next";
import styles from "../shell.module.css";

export const metadata: Metadata = { title: "Demo" };

export default function DemoPage() {
  return (
    <>
      <h1>Demo</h1>
      <p className={styles.placeholder}>Sandbox demo scenarios will appear here.</p>
    </>
  );
}

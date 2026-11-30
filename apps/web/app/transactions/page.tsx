import type { Metadata } from "next";
import styles from "../shell.module.css";

export const metadata: Metadata = { title: "Transactions" };

export default function TransactionsPage() {
  return (
    <>
      <h1>Transactions</h1>
      <p className={styles.placeholder}>Payment history and details will appear here.</p>
    </>
  );
}

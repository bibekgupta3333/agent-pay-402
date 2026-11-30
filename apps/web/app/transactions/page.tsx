import type { Metadata } from "next";
import { Suspense } from "react";
import { TransactionsScreen } from "./transactions-screen";

export const metadata: Metadata = { title: "Transactions" };

export default function TransactionsPage() {
  return (
    <>
      <h1>Transactions</h1>
      <Suspense fallback={<p role="status">Loading transactions…</p>}>
        <TransactionsScreen />
      </Suspense>
    </>
  );
}

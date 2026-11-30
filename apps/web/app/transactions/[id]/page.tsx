import type { Metadata } from "next";
import { readTransactionFilters, transactionSearch } from "../../../lib/transactions";
import { PaymentDetailScreen } from "./payment-detail-screen";

export const metadata: Metadata = { title: "Payment detail" };

export default async function PaymentDetailPage({
  params, searchParams,
}: {
  params: Promise<{ id: string }>;
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const [{ id }, query] = await Promise.all([params, searchParams]);
  const filters = readTransactionFilters({
    get(name) {
      const value = query[name];
      return Array.isArray(value) ? value[0] ?? null : value ?? null;
    },
  });

  return <PaymentDetailScreen id={id} backHref={"/transactions" + transactionSearch(filters)} />;
}

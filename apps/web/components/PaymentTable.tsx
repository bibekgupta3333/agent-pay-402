import Link from "next/link";
import type { Payment } from "../lib/api-types";
import { Hash } from "./Hash";
import { Money } from "./Money";
import { StatusChip } from "./StatusChip";
import { Table, type TableColumn, type TableState } from "./Table";

const utc = new Intl.DateTimeFormat("en-GB", {
  dateStyle: "medium", timeStyle: "medium", timeZone: "UTC",
});

export function UtcTime({ value, precise = false }: { value: string; precise?: boolean }) {
  const date = new Date(value);
  let label = value;
  if (!isNaN(date.getTime())) {
    label = precise ? date.toISOString().slice(11, 23) + " UTC" : utc.format(date);
  }
  return <time dateTime={value} title={value}>{label}</time>;
}

export function PaymentTable({
  caption, state, agents, services, search = "", showAgent = true,
}: {
  caption: string;
  state: TableState<Payment>;
  agents: ReadonlyMap<string, string>;
  services: ReadonlyMap<string, string>;
  search?: string;
  showAgent?: boolean;
}) {
  const columns: TableColumn<Payment>[] = [
    { id: "created", header: "Created (UTC)", cell: (row) => <UtcTime value={row.created_at} /> },
    {
      id: "payment",
      header: "Payment ID",
      cell: (row) => <Link href={`/transactions/${encodeURIComponent(row.id)}${search}`}>{row.id}</Link>,
    },
    { id: "agent", header: "Agent", cell: (row) => agents.get(row.agent_id) ?? <Hash value={row.agent_id} label="agent ID" /> },
    { id: "service", header: "Service", cell: (row) => services.get(row.service_id) ?? <Hash value={row.service_id} label="service ID" /> },
    { id: "amount", header: "Amount (USD)", align: "right", cell: (row) => <Money units={row.amount} /> },
    { id: "status", header: "Status", cell: (row) => <StatusChip status={row.state} reason={row.denial_reason ?? undefined} /> },
  ];
  return <Table caption={caption} columns={showAgent ? columns : columns.filter(({ id }) => id !== "agent")} state={state} rowKey={(row) => row.id} emptyMessage="No payments found." />;
}

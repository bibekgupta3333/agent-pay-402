import type { Key, ReactNode } from "react";
import styles from "./ui.module.css";

export type TableColumn<Row> = {
  id: string;
  header: string;
  cell: (row: Row) => ReactNode;
  align?: "right";
};

export type TableState<Row> =
  | { kind: "ready"; rows: readonly Row[] }
  | { kind: "loading" }
  | { kind: "error"; message: string };

type TableProps<Row> = {
  caption: string;
  columns: readonly TableColumn<Row>[];
  state: TableState<Row>;
  rowKey: (row: Row) => Key;
  emptyMessage?: string;
};

export function Table<Row>({
  caption,
  columns,
  state,
  rowKey,
  emptyMessage = "No results.",
}: TableProps<Row>) {
  const rows = state.kind === "ready" ? state.rows : [];
  let message = emptyMessage;

  if (state.kind === "loading") {
    message = "Loading…";
  } else if (state.kind === "error") {
    message = state.message;
  }

  return (
    <div className={styles.tableScroll} role="region" aria-label={caption} tabIndex={0}>
      <table className={styles.table}>
        <caption className={styles.visuallyHidden}>{caption}</caption>
        <thead>
          <tr>
            {columns.map((column) => (
              <th key={column.id} scope="col" data-align={column.align}>{column.header}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={rowKey(row)}>
              {columns.map((column) => (
                <td key={column.id} data-align={column.align}>{column.cell(row)}</td>
              ))}
            </tr>
          ))}
          {rows.length === 0 && (
            <tr>
              <td colSpan={columns.length} className={styles.tableMessage}>
                <span role={state.kind === "error" ? "alert" : "status"}>{message}</span>
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}

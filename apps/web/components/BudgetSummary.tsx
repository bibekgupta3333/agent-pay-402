import type { Budget } from "../lib/api-types";
import { BudgetBar } from "./BudgetBar";
import { Money } from "./Money";
import styles from "./dashboard.module.css";

export function BudgetSummary({ budget }: { budget: Budget }) {
  return (
    <>
      <dl className={styles.budgetMetrics}>
        <div><dt>Limit</dt><dd><Money units={budget.limit} /></dd></div>
        <div><dt>Spent</dt><dd><Money units={budget.spent} /></dd></div>
        <div><dt>Reserved</dt><dd><Money units={budget.reserved} /></dd></div>
        <div><dt>Available</dt><dd><Money units={budget.available} /></dd></div>
      </dl>
      <BudgetBar budget={budget} />
    </>
  );
}

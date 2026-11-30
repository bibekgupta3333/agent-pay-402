import { Money } from "../../components/Money";
import { StatusChip } from "../../components/StatusChip";
import { Table, type TableColumn } from "../../components/Table";
import type { DemoRun, DemoScenario } from "../../lib/api-types";
import { runStatus } from "../../lib/demo";
import styles from "../../components/dashboard.module.css";
import demoStyles from "./demo.module.css";

type Check = DemoRun["checks"][number];
const moneyChecks = new Set(["spent", "reserved", "available", "overspend", "reserved_while_unknown", "reserved_after"]);

function value(name: string, actual: string) {
  return moneyChecks.has(name) && /^-?\d+$/.test(actual) ? <Money units={actual} /> : actual;
}

const columns: TableColumn<Check>[] = [
  { id: "check", header: "Check", cell: ({ name, invariant }) => (
    <>{name.replaceAll("_", " ")}{invariant && <small className={demoStyles.invariant}>{invariant}</small>}</>
  ) },
  { id: "expected", header: "Expected", cell: (check) => value(check.name, check.expected) },
  { id: "actual", header: "Actual", cell: (check) => value(check.name, check.actual) },
  { id: "result", header: "Result", cell: (check) => <StatusChip status={check.passed ? "PASS" : "FAIL"} /> },
];

export function ScenarioCard({
  name, description, result, active, disabled, run,
}: {
  name: DemoScenario;
  description: string;
  result?: DemoRun;
  active: boolean;
  disabled: boolean;
  run: () => void;
}) {
  const status = active ? "RUNNING" : runStatus(result);
  return (
    <section className={`${styles.panel} ${styles.stack}`} aria-labelledby={`demo-${name}`}>
      <div className={styles.row}>
        <h2 id={`demo-${name}`}>{name}</h2>
        <div className={demoStyles.actions}>
          {status ? <StatusChip status={status} /> : <span className={demoStyles.note}>Not run</span>}
          <button type="button" className={styles.button} onClick={run} disabled={disabled} aria-label={`Run ${name}`}>Run</button>
        </div>
      </div>
      <p className={demoStyles.note}>{description}</p>
      {result && !active && (
        <div className={demoStyles.checks}>
          <Table caption={`${name} checks`} columns={columns} state={{ kind: "ready", rows: result.checks }}
            rowKey={(check) => check.name} emptyMessage="The runner returned no checks." />
        </div>
      )}
    </section>
  );
}

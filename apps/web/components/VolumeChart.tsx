import type { DailyVolume } from "../lib/api-types";
import { formatUsd, formatUsdc } from "../lib/money";
import styles from "./charts.module.css";

const plotTop = 8n;
const baseline = 148n;
const plotHeight = baseline - plotTop;

export function VolumeChart({ points }: { points: readonly DailyVolume[] }) {
  const rows = points.map(({ date, volume }) => ({ date, amount: BigInt(volume) }));
  const peak = rows.reduce((max, { amount }) => amount > max ? amount : max, 0n);
  const band = 96 / (rows.length || 1);

  return (
    <figure className={styles.figure}>
      <figcaption className={styles.caption}>Daily settled volume (USD)</figcaption>
      {rows.length === 0 ? (
        <p className={styles.empty}>No volume data.</p>
      ) : (
        <>
          <div className={styles.chartScroll} role="region" aria-label="Daily volume chart" tabIndex={0}>
            <svg
              className={styles.chart}
              width="100%"
              height="176"
              style={{ minWidth: rows.length * 42 + 16 }}
              role="img"
              aria-label="Bar chart of daily settled volume in UTC. Exact amounts are listed under Daily values."
            >
              <line className={styles.axis} x1="2%" y1={plotTop.toString()} x2="2%" y2={baseline.toString()} />
              <line className={styles.axis} x1="2%" y1={baseline.toString()} x2="98%" y2={baseline.toString()} />
              {rows.map(({ date, amount }, index) => {
                const height = peak > 0n && amount > 0n ? (amount * plotHeight + peak - 1n) / peak : 0n;
                const center = 2 + band * (index + 0.5);

                return (
                  <g key={date}>
                    <rect
                      className={styles.volumeBar}
                      x={`${(center - band * 0.34).toFixed(3)}%`}
                      y={(baseline - height).toString()}
                      width={`${(band * 0.68).toFixed(3)}%`}
                      height={height.toString()}
                    >
                      <title>{`${date} UTC · ${formatUsd(amount)} · ${formatUsdc(amount)}`}</title>
                    </rect>
                    <text className={styles.date} x={`${center.toFixed(3)}%`} y="168" textAnchor="middle">
                      {date.slice(5)}
                    </text>
                  </g>
                );
              })}
            </svg>
          </div>
          <details className={styles.dailyValues}>
            <summary>Daily values (UTC)</summary>
            <ul>
              {rows.map(({ date, amount }) => (
                <li key={date}>
                  <time dateTime={date}>{date}</time> · {formatUsd(amount)} · {formatUsdc(amount)}
                </li>
              ))}
            </ul>
          </details>
        </>
      )}
    </figure>
  );
}

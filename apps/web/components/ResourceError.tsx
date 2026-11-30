import type { ApiError } from "../lib/api";
import { ErrorBanner } from "./ErrorBanner";
import styles from "./dashboard.module.css";

export function ResourceError({ error, retry }: { error: ApiError; retry?: () => void }) {
  return (
    <div className={styles.error}>
      <ErrorBanner error={error} />
      {retry && <button type="button" className={styles.button} onClick={retry}>Retry</button>}
    </div>
  );
}

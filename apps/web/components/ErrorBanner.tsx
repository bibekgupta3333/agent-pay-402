import type { ApiError } from "../lib/api";
import styles from "./ui.module.css";

export function ErrorBanner({ error }: { error: ApiError }) {
  const title = error.problem?.title || "Request failed";

  return (
    <div className={styles.errorBanner} role="alert">
      <strong>{title}</strong>
      {error.message !== title && <p>{error.message}</p>}
      {error.requestId && <p>Request ID <code>{error.requestId}</code></p>}
    </div>
  );
}

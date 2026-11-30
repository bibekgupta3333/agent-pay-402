"use client";

import { useRef, useState } from "react";
import styles from "./ui.module.css";

export function Hash({ value, label = "hash", truncate = true }: {
  value: string; label?: string; truncate?: boolean;
}) {
  const [feedback, setFeedback] = useState<{ value: string; message: string }>();
  const copyRequest = useRef(0);
  const abbreviated = truncate && value.length > 11;
  const display = abbreviated ? value.slice(0, 6) + "…" + value.slice(-4) : value;

  async function copy() {
    const request = ++copyRequest.current;
    let message = "Copied.";

    try {
      await navigator.clipboard.writeText(value);
    } catch {
      message = "Unable to copy.";
    }

    if (request === copyRequest.current) setFeedback({ value, message });
  }

  return (
    <span className={styles.hash}>
      <code title={value}>
        {abbreviated ? <>
          <span aria-hidden="true">{display}</span>
          <span className={styles.visuallyHidden}>{value}</span>
        </> : value}
      </code>
      <button type="button" className={styles.button} onClick={copy} aria-label={`Copy ${label}`}>
        Copy
      </button>
      <span role="status" className={styles.feedback}>
        {feedback?.value === value ? feedback.message : ""}
      </span>
    </span>
  );
}

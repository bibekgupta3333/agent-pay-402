import type { Metadata } from "next";
import type { ReactNode } from "react";
import { ScreenNav } from "./screen-nav";
import styles from "./shell.module.css";
import "./globals.css";

export const metadata: Metadata = {
  title: { default: "AgentPay", template: "%s | AgentPay" },
  description: "AgentPay sandbox operator dashboard",
};

export default function RootLayout({ children }: Readonly<{ children: ReactNode }>) {
  return (
    <html lang="en">
      <body className={styles.shell}>
        <a href="#main-content" className={styles.skipLink}>Skip to content</a>
        <header className={styles.header}>
          <span className={styles.brand}>AgentPay</span>
          <span className={styles.badge}>Sandbox · Base Sepolia</span>
        </header>
        <div className={styles.layout}>
          <ScreenNav />
          <main id="main-content" tabIndex={-1} className={styles.main}>
            {children}
          </main>
        </div>
      </body>
    </html>
  );
}

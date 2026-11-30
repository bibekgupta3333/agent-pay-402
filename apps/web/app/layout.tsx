import type { Metadata } from "next";
import { connection } from "next/server";
import type { ReactNode } from "react";
import { AdminSession, SignOut } from "../components/AdminSession";
import { DemoSession } from "./demo/demo-session";
import { demoEnabled } from "../lib/demo-config";
import { ScreenNav } from "./screen-nav";
import styles from "./shell.module.css";
import "./globals.css";

export const metadata: Metadata = {
  title: { default: "AgentPay", template: "%s | AgentPay" },
  description: "AgentPay sandbox operator dashboard",
};

export default async function RootLayout({ children }: Readonly<{ children: ReactNode }>) {
  await connection();
  const enableDemo = demoEnabled();
  return (
    <html lang="en">
      <body className={styles.shell}>
        <AdminSession>
          <a href="#main-content" className={styles.skipLink}>Skip to content</a>
          <header className={styles.header}>
            <span className={styles.brand}>AgentPay</span>
            <div className={styles.headerActions}>
              <span className={styles.badge}>Sandbox · Base Sepolia</span>
              <SignOut />
            </div>
          </header>
          <div className={styles.layout}>
            <ScreenNav demoEnabled={enableDemo} />
            <main id="main-content" tabIndex={-1} className={styles.main}>
              <DemoSession enabled={enableDemo}>{children}</DemoSession>
            </main>
          </div>
        </AdminSession>
      </body>
    </html>
  );
}

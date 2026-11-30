"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { demoEnabled } from "../lib/demo";
import styles from "./shell.module.css";

const screens = [
  { href: "/", label: "Overview" },
  { href: "/agents", label: "Agents" },
  { href: "/transactions", label: "Transactions" },
  { href: "/demo", label: "Demo" },
] as const;

export function ScreenNav() {
  const pathname = usePathname();

  return (
    <nav aria-label="Screens" className={styles.nav}>
      {screens.filter(({ href }) => href !== "/demo" || demoEnabled).map(({ href, label }) => {
        const exact = pathname === href;
        const inSection = href !== "/" && pathname.startsWith(href + "/");

        return (
          <Link key={href} href={href} aria-current={exact ? "page" : inSection ? "location" : undefined}>
            {label}
          </Link>
        );
      })}
    </nav>
  );
}

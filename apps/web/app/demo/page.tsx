import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { demoEnabled } from "../../lib/demo-config";
import { DemoScreen } from "./demo-screen";

export const metadata: Metadata = { title: "Demo" };

export default function DemoPage() {
  if (!demoEnabled()) notFound();
  return <DemoScreen />;
}

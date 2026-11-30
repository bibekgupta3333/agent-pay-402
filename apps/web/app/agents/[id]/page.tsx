import type { Metadata } from "next";
import { AgentDetailScreen } from "./agent-detail-screen";

export const metadata: Metadata = { title: "Agent detail" };

export default async function AgentDetailPage({ params }: { params: Promise<{ id: string }> }) {
  return <AgentDetailScreen id={(await params).id} />;
}

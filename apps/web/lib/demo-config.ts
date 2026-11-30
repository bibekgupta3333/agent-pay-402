export function demoEnabled(): boolean {
  return (process.env.AGENTPAY_WEB_DEMO_MODE ?? process.env.NEXT_PUBLIC_AGENTPAY_DEMO_MODE) === "true";
}

# AgentPay dashboard

Use Node 22. In this directory, run `npm ci` and `npm run dev`. Open the dashboard on `http://localhost:3000` and enter the admin token configured on your sandbox API. The token stays in the open tab's memory until sign-out, a rejected session, or a reload.

The API defaults to `http://localhost:8080`. To use a different API origin, set `NEXT_PUBLIC_AGENTPAY_API_URL` in `.env.local` before starting or building the app. The API must allow the dashboard origin and the `Authorization` header through CORS.

Basescan links are enabled only when `NEXT_PUBLIC_AGENTPAY_FACILITATOR=public`. Set it for a public Base Sepolia sandbox. If a backend contains both mock and public payments, its payment detail response must omit synthetic transaction hashes.

Run `npm run lint`, `npm test`, and `npm run build` to verify the app.

The Agents screen supports registration, status changes, and sandbox top-ups. The policy view reads the agent's current limits when available. Cross-origin status changes and funding require the API to allow the `If-Match` and `Idempotency-Key` request headers, respectively.

To show Demo, set `NEXT_PUBLIC_AGENTPAY_DEMO_MODE=true` before starting or building the web app and `DEMO_MODE=true` on the sandbox API. Leave both flags off for other environments. The live feed looks for one newly active demo agent while a run is pending and switches to the agent ID in the final response. If the identity is ambiguous or the agent list is incomplete, the feed waits for the final response.

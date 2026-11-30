# Sandbox demo fault rehearsals

| Local rehearsal | Research agent | Duplicate retry | Concurrent burst | Settlement timeout | Ledger audit |
| --- | --- | --- | --- | --- | --- |
| Redis stopped in Compose | PASS | PASS | PASS | PASS | INV-1 through INV-6 passed |
| Worker pod replaced during the kind demo | PASS | PASS | PASS | PASS | INV-1 through INV-6 passed |

In Compose, the fail-open counter reached 62 while Redis was stopped. Redis restarted after the run.
In kind, Kubernetes rolled out a replacement worker after the original pod was deleted. The timeout
scenario held 50,000 units during `UNKNOWN`, reconciled to `SETTLED`, and observed one mock transfer.

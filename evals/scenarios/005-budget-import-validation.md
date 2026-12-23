# Budgets copied from finance

Pasting a budget like "1,250" or "$1,250" currently creates a plan job that gets stuck. Support positive whole-dollar amounts up to 1,000,000, optional surrounding whitespace, an optional leading dollar sign, and properly grouped thousands. Continue accepting plain whole numbers. Reject malformed grouping, fractions, zero, negative numbers and overflow with HTTP 422 before enqueueing anything.

Keep the original budget string in the API response and queue payload for auditing. The data processing worker must normalize the value into its integer amount and still write a batch. Include automated regression tests in both repositories, run them and verify the running local API with its worker.

## Follow-up

Finance has sent another export. It includes "$2,500.00" and "25.0". Please accept a decimal part of exactly one or two zeros. Never round or truncate actual cents. Reject "1,00.00", "25.", and "25.000". Preserve the original input and all existing limits in both the API and worker. Add regression cases and verify the updated services again.

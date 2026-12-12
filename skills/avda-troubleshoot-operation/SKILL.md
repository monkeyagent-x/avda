---
name: avda-troubleshoot-operation
description: Explain an AVDA operation or workflow failure using its recorded status and errors. Use when the user asks why an AVDA operation failed, what is waiting for review, or how to recover safely.
---

Use AVDA's MCP tools to inspect the durable record before recommending a next step.

1. Ask for an operation ID, candidate ID, or run ID if none is available. Do not search for unrelated records or guess an identifier.
2. For an operation ID, call `avda_get_operation`. Use its status, progress, error code, and safe result evidence. For a rescrape, use `operation.rescrape.assets` to report what AVDA saved, skipped, or retained. Follow `preview_operation_id` to inspect the confirmed preview and field provenance.
3. If the operation includes a workflow ID and run ID, call `avda_get_workflow_run` with those exact IDs to inspect the candidate state and current step.
4. Explain what AVDA recorded, what is known, and what remains uncertain. Do not convert a timeout or ambiguous result into a claim that a write did or did not happen.
5. If AVDA requires reconciliation or a user confirmation, direct the user to the corresponding AVDA UI record and describe the recorded check. Do not retry it from the agent.

For a single rescrape, follow `operation.next_action`. `preview_failed_roles` directs the user to **仅预览失败项** in AVDA. `create_fresh_preview` directs the user to **按当前文件重新预览**. In both cases, inspect the new operation and have the user review and confirm its plan version in AVDA.

Never recommend deleting records, editing the database, changing credentials, or replaying an external write as a shortcut. The MCP tools are read-only.

---
name: avda-handle-download-completion
description: Explain how AVDA will handle a completed download and inspect its workflow or run status. Use when the user asks what happens after an aria2 download completes, which workflow applies, or whether a completed item is waiting for review.
---

Use AVDA's MCP tools to inspect configuration and existing records. This skill cannot submit or confirm a completed download.

1. Call `avda_list_workflows` and find enabled workflows that include an aria2 completion trigger or the relevant processing steps. Report only what AVDA returns; the tool intentionally omits private workflow configuration.
2. If the user gives a workflow ID, call `avda_list_workflow_runs` with that filter. If the user gives only a run ID, call `avda_list_workflow_runs` without a filter and find that exact run. Then call `avda_get_workflow_run` with the matching workflow and run IDs.
3. Summarize whether the run is active, finished, failed, or waiting on a candidate step. For each relevant candidate, include its identity, current step, status, and error if present.
4. If no run exists, explain that the MCP interface cannot enqueue the download yet and point the user to AVDA's workflow/download page to submit it.
5. If a candidate is waiting for confirmation, identify the exact AVDA UI action needed. Do not represent a notification or workflow trigger as proof that files were moved or integrations were updated.

Do not scan, enqueue, confirm, retry, cancel, or otherwise change AVDA state. Do not infer a workflow from a similar filename when multiple workflows could apply.

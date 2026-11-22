---
name: avda-check-duplicates
description: Check whether an AVDA media work already appears in Jellyfin, Notion, or configured local folders. Use when the user asks to find duplicates or verify whether a numbered work is already present.
---

Use this skill with AVDA's MCP tools to compare records. It is a read-only check.

1. Get an exact work number from the user or the current conversation. If the user only gives a title, search by title but report the results as possible matches; ask before treating any as the same work.
2. Call `avda_search` with the exact number and the sources the user requests. If no sources were specified, use `jellyfin`, `notion`, and `local`; omit unavailable or unconfigured sources only when the tool reports that state.
3. Compare the complete numbered identity, case-insensitively and with surrounding whitespace trimmed. Preserve meaningful suffixes and punctuation. A similar title, actor, cover, or release group is not proof of identity.
4. Keep every source's results and failures separate. Distinguish an exact-identity match, a title-only possible match, no result, and a source that could not be checked.
5. Report the exact identity, source, title, and safe relative path or page link when returned. Never guess a local absolute path or claim that an unchecked source has no duplicate.
6. If the result is ambiguous, show the competing records and ask the user which one they mean.

Do not start a workflow, move files, edit Notion, remove a JavDB list entry, or retry an operation. AVDA MCP tools in this release do not perform those actions.

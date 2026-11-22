// Package jellyfin provides a bounded Jellyfin client for read-only queries and
// explicit path-change notifications.
//
// Jellyfin's POST /Library/Media/Updated accepts Updates entries with Path and
// UpdateType (Created, Modified, or Deleted). This path-aware notification is
// preferable to POST /Library/Refresh, which has no path argument and starts a
// whole-library scan. The server may process notifications asynchronously;
// callers must separately confirm ingestion. Jellyfin's POST
// /Items/{itemId}/Refresh refreshes metadata for a known item and cannot discover
// an item that has not yet been indexed.
//
// The official 10.10.7, 10.11.6, and 12.3 OpenAPI snapshots retain these
// operation contracts. The 10.11+ specs add HTTP 503 responses for temporary
// unavailability. Reports against 10.11.6 describe delayed/whole-library-like
// behavior for path notifications, so a successful HTTP response must not be
// treated as proof that a particular archive was indexed. See Jellyfin issue
// #16176 for that version-specific operational uncertainty.
//
// GET /Items has no path query parameter in those OpenAPI versions. FindByPath
// requests recursive items with Fields=Path and bounded pagination, then only
// accepts an exact, case-sensitive path match after lexical cleaning. It never
// infers ingestion from a title or filename alone. The lookup is capped at
// 10,000 items, 50 pages, 16 MiB total response data, and 30 seconds; reaching
// a cap returns an incomplete-search error rather than a false not-found.
//
// References:
//   - https://api.jellyfin.org/#tag/Library/operation/PostUpdatedMedia
//   - https://api.jellyfin.org/#tag/Library/operation/RefreshLibrary
//   - https://api.jellyfin.org/#tag/Library/operation/RefreshItem
//   - https://api.jellyfin.org/#tag/Items/operation/GetItems
//   - https://fra1.mirror.jellyfin.org/main/files/releases/openapi/stable/jellyfin-openapi-10.10.7.json
//   - https://fra1.mirror.jellyfin.org/main/files/releases/openapi/stable/jellyfin-openapi-10.11.6.json
//   - https://fra1.mirror.jellyfin.org/main/files/releases/openapi/stable/jellyfin-openapi-12.3.json
//   - https://github.com/jellyfin/jellyfin/issues/16176
//
// The client also reads the server's Recently Added endpoint and basic system
// information. It does not modify library or user data beyond the explicit
// path-change notification.
//
// AVDA-generated NFO files default to the normalized public identity as their
// filename (for example, MIDA-686.nfo). Recognition by a particular Jellyfin
// server or metadata provider must be verified against that server; this
// package does not perform that check.
package jellyfin

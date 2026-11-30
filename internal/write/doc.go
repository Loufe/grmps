// Package write changes Gramps records through one path: a plan of steps that
// can be previewed, then executed under a machine-wide lock, with each update
// checked against a fresh read and every write's stored result taken from the
// transaction the server returns. Session.Send sends every request that can
// change the tree or its settings, under a Change that a declaration counts
// against --max-record-changes or that names an exemption.
//
// Files are grouped by workflow prefix:
//
//   - unprefixed: the shared core, covering the runtime and sessions, review
//     hashes, steps, execution and outcomes
//   - guard: original-state checks, including person write guards
//   - effects: native transaction effects, lost-response resolution and rebasing
//   - mutation: guarded record, event, evidence, family and task edits
//
// Workflow subpackages build on the exported session primitives (ReviewFlow,
// Reviewed, Session.Declare, Session.Send, Rejected, VerificationContext and
// ResolveLost):
//
//   - write/settings: administration, bookmark, saved filter, name format,
//     researcher, sync token and calendar token settings
//   - write/native: imports, sync and maintenance under the native fence,
//     undo and raw API calls
//   - write/merge: reviewed record, duplicate and tag merges
//   - write/media: uploads, original replacement, reference links, face tags
//     and private staged snapshots
//   - write/reconcile: saved collection reconciliation plans, built on the
//     merge and media workflows
//
// Smaller single-file workflows (DNA evidence, map edits, note normalization
// and deletion) keep unprefixed names. Write does not depend on audit: audit
// finding tasks and repairs live in audit/repair. Duplicate merges in
// write/merge compare records by audit's duplicate identity.
package write

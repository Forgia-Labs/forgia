// Package contract implements the Forgia v1 contract foundation: JSON schemas
// and their offline validator, canonical JSON (RFC 8785 restricted to
// integers), Go types, the FD/SDD pair loader, Markdown rendering and
// extraction, pair checks, the write protocol (Commit) and Repair.
//
// A contract is a pair of files, <ID>.md (generated blocks plus a human
// rationale) and <ID>.json (the authoritative structured contract, which
// binds the Markdown by SHA-256), next to a lifecycle.json written first by
// create. All writes use *vault.Tx primitives under the vault lock held by the
// caller; reads use Store methods and therefore the deny policy. Messages
// never contain file contents.
//
// Permissions, pins, lifecycle rules and bundles live in sibling files owned
// by other work packages; this package only defines the interfaces (Checks)
// they implement.
package contract

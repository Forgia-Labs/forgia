// Package archive is the read side of the FD-012 archive: schemas, archive
// items and manifests, ZIP writing and safe reading, pack indexes, the
// catalog, resolution, extraction outside the vault, release indexes, verify
// and the catalog implementation of contract.Derived.
//
// Locks: the archive lock is taken before the vault lock, never the reverse.
// Every call to the vault primitives that lock or hash goes through lock.go,
// so tests can observe it (Kit.Trace). Reads (Resolver, Extract, ListItems,
// Counts, CatalogDerived) take neither lock.
//
// This package deletes nothing in the vault. Transactions (journal, pack,
// prune, repack, recover) belong to a separate set of files.
package archive

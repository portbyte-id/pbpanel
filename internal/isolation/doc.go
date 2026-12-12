// Package isolation holds the host-side pieces of per-site isolation (docs/design/
// site-isolation-plan.md): the names and the uid range of a site's user, the
// ownership journal an isolate or revert job writes before it changes any file,
// the descriptor-based walk that changes the owner of a site's tree, and the
// rollback that replays the journal. The sites package runs the jobs; this package
// has no database and no nginx or PHP knowledge.
package isolation

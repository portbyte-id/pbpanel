// Package confedit applies managed config changes: snapshot, atomic write,
// validate, reload, roll back, keep history.
//
// Every config file the panel manages is written through Editor.Apply and
// nowhere else. One apply is all-or-nothing across its files: either every file
// is in place and every service has validated, reloaded and reported healthy, or
// every file is back to its previous bytes.
//
// An apply also survives the daemon dying halfway: the previous state of every
// file goes into a journal on disk before the first write, and Recover puts
// those files back at boot before anything reloads a service.
package confedit

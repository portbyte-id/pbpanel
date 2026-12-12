// Package du measures what fills a disk: a folder tree sized in allocated
// blocks (the space the disk actually holds, not the apparent size), the
// largest files, and the totals per panel owner (a site, the panel itself,
// Docker, the system). A scan stays on one filesystem, never follows a
// symbolic link, counts each hard-linked inode once, and runs on a thread whose
// I/O priority is the idle class, so it yields to the server's own work.
//
// Scans are stored with the panel database (table du_scans) and two per mount are
// kept, so growth is the difference between the two most recent trees.
package du
